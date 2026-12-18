package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/phpinstall"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// commandsWithoutPHPChoice run before, or without, the PHP a project chose: pico php itself, which
// installs and chooses it, and the commands that never run PHP.
var commandsWithoutPHPChoice = []string{"php", "list", "help", "about", "self-update", "_complete", "completion", "config", "clear-cache"}

// usePHPChoice resolves the PHP for the working folder and, when Pico installed it, runs the command
// with it: PHP_BINARY, its folder first on PATH and the shared php.ini. Without a choice the
// environment stays as it is, so Pico runs the PHP Composer would.
func (a *App) usePHPChoice(ctx context.Context, input *Input, out *ui.IO, env *Env, command string, found bool) error {
	if !found || command == "" || slices.Contains(commandsWithoutPHPChoice, command) ||
		input.hasParameterOption([]string{"--version", "-V", "--help", "-h"}, true) {
		return nil
	}
	m, err := phpinstall.Local(env.Getenv)
	if err != nil {
		return nil //nolint:nilerr // without HOME there are no builds, and the command reports HOME itself.
	}
	r, err := m.Resolve(getwd(env), phpinstall.ShimDir(env.Getenv), env.Getenv)
	if err != nil {
		return consoleErrorf("%s", err.Error()).titled("Pico cannot tell which PHP to run", ui.Escape(err.Error()))
	}
	if r.Missing {
		if r, err = a.installMissingPHP(ctx, out, env, m, r); err != nil {
			return err
		}
	}
	if !r.Managed() {
		return nil
	}
	if err := checkRequiredPHP(out, env, r, ignoresPlatformPHP(input)); err != nil {
		return err
	}
	path, _ := env.Getenv("PATH")
	for key, value := range m.RunEnv(r, path) {
		if err := env.Setenv(key, value); err != nil {
			return err
		}
	}
	return nil
}

// installMissingPHP asks before it downloads a chosen build that is not installed. Without a terminal
// to ask on, it stops with the command that installs it.
func (a *App) installMissingPHP(ctx context.Context, out *ui.IO, env *Env, m *phpinstall.Manager, r phpinstall.Resolution) (phpinstall.Resolution, error) {
	what, plain := "PHP "+r.Line()+" · "+r.Set, "PHP "+r.Line()+" ("+r.Set+")"
	install := "pico php install " + r.Line() + setFlag(r.Set)
	source := filepath.Base(r.File) + " pins it"
	if r.Source == phpinstall.FromGlobal {
		source = "The global choice names it"
	}
	if !out.Interactive || !out.Terminal {
		return r, ui.Failure(plain+" is not installed. "+source+". Run \""+install+"\" first.",
			ui.Escape(what+" is not installed"),
			ui.Escape(source+". Pico downloads PHP only when you ask, and it could not ask here (no terminal, or --no-interaction).")).
			WithTry(install + " <pico-muted>then run this command again</pico-muted>").Err()
	}
	full, err := a.phpManager(out, env)
	if err != nil {
		return r, err
	}
	b, err := full.LatestFor(ctx, r.Set, r.Version)
	if err != nil {
		return r, err
	}
	yes, err := out.Confirm(ctx, ui.Question{
		Composer: " <pico-accent>?</pico-accent> " + ui.Escape("Download PHP "+b.Version+" ("+r.Set+"), "+diskSize(b.Size)+"? ") + "<pico-muted>(Y/n)</pico-muted> ",
		Title:    ui.Escape("Download PHP " + b.Version + " · " + r.Set + "?"),
		Body: ui.Escape(filepath.Base(r.File)+" chooses PHP "+r.Version+" with the "+r.Set+" set, and it is not installed.") + "\n" +
			ui.Escape("The download is "+diskSize(b.Size)+" from static-php.dev."),
	}, true)
	if err != nil {
		return r, err
	}
	if !yes {
		return r, &ExitError{Code: 1, Err: ui.Failure(plain+" is not installed.",
			ui.Escape(what+" is not installed"), "Pico downloaded nothing.").WithTry(install).Err()}
	}
	if err := full.EnsureIni(); err != nil {
		return r, err
	}
	result, err := full.Install(ctx, b, nil)
	if err != nil {
		return r, err
	}
	done := func(text string) {
		out.WriteError("  <pico-success>" + checkMark(out) + "</pico-success> " + ui.Escape(text))
	}
	if result.Cached {
		done("Reused " + b.File + " from the cache")
	} else {
		done("Downloaded " + b.File + " (" + diskSize(b.Size) + ")")
	}
	done("Checksum matches the StaticPHP index")
	out.WriteError("")
	installed, err := full.Resolve(getwd(env), phpinstall.ShimDir(env.Getenv), env.Getenv)
	if err == nil && installed.Missing {
		err = errors.New("PHP " + b.Version + " (" + r.Set + ") was installed, but it does not match " + r.Version + ".")
	}
	return installed, err
}

// checkRequiredPHP stops when the chosen build is outside the project's require.php, and warns when
// config.platform.php names another minor line, since the lock then fits a PHP the project does not run.
func checkRequiredPHP(out *ui.IO, env *Env, r phpinstall.Resolution, ignored bool) error {
	file, err := composerconfig.ComposerFile(composerconfig.Env(env.Getenv))
	if err != nil {
		return nil //nolint:nilerr // the command reports a bad COMPOSER itself.
	}
	if !filepath.IsAbs(file) {
		file = filepath.Join(getwd(env), file)
	}
	data, err := os.ReadFile(file) // #nosec G304 -- the project's composer.json.
	if err != nil {
		return nil //nolint:nilerr // no project, nothing to check.
	}
	var manifest struct {
		Require map[string]any `json:"require"`
		Config  struct {
			Platform map[string]any `json:"platform"`
		} `json:"config"`
	}
	if json.Unmarshal(data, &manifest) != nil {
		return nil //nolint:nilerr // the command reports a broken composer.json itself.
	}
	chooser := filepath.Base(r.File)
	if required, ok := manifest.Require["php"].(string); ok {
		constraint, err := version.ParseConstraints(required)
		normalized, normErr := version.Normalize(r.Build.Version)
		if err == nil && normErr == nil && !ignored && !constraint.Matches(version.NewSingle(version.OpEQ, normalized)) {
			plain := "PHP " + r.Build.Version + " does not fit require.php " + required
			return ui.Failure(plain+". "+chooser+" chooses it.", ui.Escape(plain),
				ui.Escape(chooser+" chooses PHP "+r.Version+", and "+ui.ManifestName()+" requires php "+required+". Pico stopped before resolving.")).
				WithTry("pico php pin <pico-muted>a version that fits</pico-muted>").Err()
		}
	}
	if platform, ok := manifest.Config.Platform["php"].(string); ok && phpinstall.LineOf(platform) != r.Build.Line {
		platformNotice(out, platform, r.Build.Version)
	}
	return nil
}

// ignoresPlatformPHP reports whether the command skips the php requirement, as --ignore-platform-reqs
// and --ignore-platform-req=php do for the resolver.
func ignoresPlatformPHP(input *Input) bool {
	for _, token := range input.tokens {
		if token == "--ignore-platform-reqs" || token == "--ignore-platform-req=php" || token == "--ignore-platform-req=php+" {
			return true
		}
	}
	return slices.Contains(input.tokens, "--ignore-platform-req") && slices.Contains(input.tokens, "php")
}

// platformNotice warns that config.platform.php and the PHP Pico runs are on different lines.
func platformNotice(out *ui.IO, platform, running string) {
	text := "config.platform.php is " + platform + ", but Pico runs PHP " + running + ". The lock is built for one and runs on the other."
	ui.Report(out, ui.Normal, ui.Warning("<warning>"+ui.Escape(text)+"</warning>",
		ui.Escape("config.platform.php is "+platform+", Pico runs "+running),
		"The lock is built for one PHP and runs on the other."))
}
