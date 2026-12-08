package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/manifest"
	"github.com/WendellAdriel/pico/internal/manifestname"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/picoconfig"
	"github.com/WendellAdriel/pico/internal/store"
	"github.com/WendellAdriel/pico/internal/ui"
)

// commandsWithoutProject never look for a composer.json in parent directories.
var commandsWithoutProject = []string{"list", "init", "about", "help", "diagnose", "self-update", "global", "create-project", "outdated", "store", "workspace"}

// proxyCommands run another command, which does its own checks.
var proxyCommands = []string{"global", "outdated"}

// factory returns the loader for Composer's configuration, reading the same environment as the command.
func (a *App) factory(out *ui.IO, env *Env) *composerconfig.Factory {
	return &composerconfig.Factory{Env: composerconfig.Env(env.Getenv), Environ: env.Environ, IO: out}
}

// commandNameBeforeBinding resolves the first argument to a command name, as doRunComposer does. found is
// false when no command matches.
func (a *App) commandNameBeforeBinding(input *Input) (name string, found bool) {
	raw := input.firstArgument()
	if raw == "" {
		return "", true
	}
	command, err := a.registry.find(raw, a.width)
	if err != nil {
		return "", false
	}
	return command.Name, true
}

// useParentProject looks for a composer.json in the parent directories when the current one has none,
// and changes to that directory when config.use-parent-dir or the person allows it. It returns the
// directory to go back to, or "".
func (a *App) useParentProject(ctx context.Context, input *Input, out *ui.IO, env *Env, command string, found bool) (string, error) {
	if found && (command == "" || slices.Contains(commandsWithoutProject, command)) {
		return "", nil
	}
	composerFile, err := composerconfig.ComposerFile(composerconfig.Env(env.Getenv))
	if err != nil {
		return "", err
	}
	if _, err := env.Stat(composerFile); err == nil {
		return "", nil
	}
	config, err := a.factory(out, env).CreateConfig(getwd(env))
	if err != nil {
		return "", err
	}
	useParent, err := config.Get("use-parent-dir", 0)
	if err != nil || useParent == false {
		return "", err
	}
	if command == "config" && (input.hasParameterOption([]string{"--file"}, true) || input.hasParameterOption([]string{"-f"}, true)) {
		return "", nil
	}
	if input.hasParameterOption([]string{"--help"}, true) || input.hasParameterOption([]string{"-h"}, true) {
		return "", nil
	}

	cwd := getwd(env)
	home := userHome(env)
	for dir := filepath.Dir(cwd); filepath.Dir(dir) != dir && dir != home; dir = filepath.Dir(dir) {
		if _, err := env.Stat(dir + "/" + composerFile); err != nil {
			continue
		}
		drawn := out.DrawsReports()
		if useParent != true && !out.Interactive {
			if drawn {
				out.WriteError(" <pico-warning>!</pico-warning> No project here. Found one in <pico-name>" + ui.Escape(dir) + "</pico-name>: run interactively, or set use-parent-dir to true.")
			} else {
				out.WriteError("<info>No composer.json in current directory, to use the one at " + dir + " run interactively or set config.use-parent-dir to true</info>")
			}
			return "", nil
		}
		if useParent != true {
			use, err := out.Confirm(ctx, ui.Question{
				Composer: "<info>No composer.json in current directory, do you want to use the one at " + dir + "?</info> [<comment>y,n</comment>]? ",
				Title:    "Use the project in <pico-name>" + ui.Escape(dir) + "</pico-name>?",
				Body:     "There's no pico.yaml or composer.json in this directory.",
			}, true)
			if err != nil || !use {
				return "", err
			}
			if drawn {
				out.WriteError(` <pico-muted>Tip: run "pico config --global use-parent-dir true" to always use the parent directory.</pico-muted>`)
			} else {
				out.WriteError(`<info>Always want to use the parent dir? Use "composer config --global use-parent-dir true" to change the default.</info>`)
			}
		} else if drawn {
			out.WriteError(" <pico-accent>›</pico-accent> Using the project in <pico-name>" + ui.Escape(dir) + "</pico-name>")
		} else {
			out.WriteError("<info>No composer.json in current directory, changing working directory to " + dir + "</info>")
		}
		if err := env.Chdir(dir); err != nil {
			return "", err
		}
		return cwd, nil
	}
	return "", nil
}

// composerValue is COMPOSER as Composer reads it.
func composerValue(env *Env) string {
	value, _ := env.Getenv("COMPOSER")
	return manifestname.Trim(value)
}

// syncManifest generates composer.json from pico.yaml before a command reads the project, and stops when
// composer.json was edited by hand. The returned project carries the command's composer.json changes back.
func syncManifest(ctx context.Context, env *Env, command string, found bool) (*manifest.Tracked, error) {
	if !found || slices.Contains(commandsWithoutProject, command) {
		return nil, nil
	}
	composer := composerValue(env)
	files := manifestname.Select(composer, func(path string) bool {
		_, err := env.Stat(path)
		return err == nil
	})
	if files.YAML == "" {
		return nil, nil
	}
	if _, err := env.Stat(files.YAML); err != nil {
		return nil, nil //nolint:nilerr // Without pico.yaml, composer.json is the manifest.
	}
	cwd := getwd(env)
	files = manifest.Files{YAML: inDirectory(cwd, files.YAML), JSON: inDirectory(cwd, files.JSON)}
	storeDir, _ := store.DefaultDir(env.Getenv)
	return manifest.Track(files, lock.ProjectPaths(files.JSON, composer).PicoLock, storeDir, func(path string) bool {
		return committedUnchanged(ctx, env, path)
	})
}

// committedUnchanged reports whether git tracks path and holds it unchanged: empty status output, for a
// file inside a work tree.
func committedUnchanged(ctx context.Context, env *Env, path string) bool {
	out, _, ok := gitutil.New(ctx, environOf(env)).Run(ctx, filepath.Dir(path), "git", "status", "--porcelain", "--untracked-files=all", "--", filepath.Base(path))
	return ok && out == ""
}

// inDirectory resolves a path against the command's working directory.
func inDirectory(cwd, path string) string {
	if filepath.IsAbs(path) || cwd == "" {
		return path
	}
	return filepath.Join(cwd, path)
}

// projectFiles names the manifest and lock the project in the working directory uses. Without a project,
// they are what pico init would write.
func projectFiles(env *Env) ui.ProjectFiles {
	exists := func(path string) bool {
		_, err := env.Stat(path)
		return err == nil
	}
	composer := composerValue(env)
	files := manifestname.Select(composer, exists)
	if !exists(files.JSON) && (files.YAML == "" || !exists(files.YAML)) {
		names := manifestname.ForInit(composer)
		return ui.ProjectFiles{Manifest: filepath.Base(names.YAML), Lock: "pico.lock"}
	}
	manifest := filepath.Base(files.JSON)
	if files.YAML != "" && exists(files.YAML) {
		manifest = filepath.Base(files.YAML)
	}
	composerLock := lock.ProjectPaths(files.JSON, composer).ComposerLock
	settings, _ := picoconfig.Load(filepath.Dir(inDirectory(getwd(env), files.JSON)))
	writesComposerLock := exists(composerLock)
	if settings.ComposerLock != nil {
		writesComposerLock = *settings.ComposerLock
	}
	if writesComposerLock {
		return ui.ProjectFiles{Manifest: manifest, Lock: filepath.Base(composerLock)}
	}
	return ui.ProjectFiles{Manifest: manifest, Lock: "pico.lock"}
}

func getwd(env *Env) string {
	cwd, err := env.Getwd()
	if err != nil {
		return ""
	}
	return cwd
}

// userHome is fsutil.Realpath(HOME ?: USERPROFILE ?: '/'), where the walk up to a parent composer.json stops.
func userHome(env *Env) string {
	home := "/"
	for _, name := range []string{"HOME", "USERPROFILE"} {
		if value, ok := env.Getenv(name); ok && value != "" && value != "0" {
			home = value
			break
		}
	}
	resolved, err := filepath.EvalSymlinks(home)
	if err != nil {
		return ""
	}
	absolute, err := filepath.Abs(resolved)
	if err != nil {
		return ""
	}
	return absolute
}

// rootChecks follows doRunComposer's checks for running as root: it clears sudo's cached credentials, and
// warns, asks, or disables plugins. It returns false when Pico must stop with exit code 1.
func (a *App) rootChecks(ctx context.Context, input *Input, out *ui.IO, env *Env, command string, found bool) (bool, error) {
	allowed, _ := env.Getenv("COMPOSER_ALLOW_SUPERUSER")
	root := false
	if !phpTruthy(allowed) && !isDocker() {
		root = isRoot()
		// Nothing Pico runs before Run returns can use sudo yet, so the clearing overlaps the command.
		cleared := make(chan struct{})
		go func() {
			defer close(cleared)
			clearSudoCredentials(env, root)
		}()
		a.sudoCleared = cleared
	}
	if mayNeedPlugins(input, command, found, root) && !a.NoPlugins {
		if root {
			out.WriteError(rootWarning)
			proceed := false
			if out.Interactive {
				var err error
				if proceed, err = out.Confirm(ctx, ui.Question{Composer: rootQuestion, Title: "Continue as root?"}, true); err != nil {
					return false, err
				}
			}
			if !proceed {
				out.WriteError(" <pico-danger>✗</pico-danger> Stopped: plugins must not load as root. Set COMPOSER_ALLOW_SUPERUSER=1 to allow them.")
				return false, nil
			}
			root = false
		}
		c := &Context{Ctx: ctx, IO: out, Input: input, App: a, Env: env}
		if _, err := c.tryProject(); err != nil {
			return false, a.annotateParsingError(out, env, err)
		}
	}
	if !a.NoPlugins && root && !out.Interactive {
		out.WriteError(" <pico-warning>!</pico-warning> Plugins are disabled in this non-interactive root session. Set COMPOSER_ALLOW_SUPERUSER=1 to allow them.")
		a.NoPlugins = true
	}
	if !root || slices.Contains(proxyCommands, command) || command == "self-update" || command == "_complete" {
		return true, nil
	}
	out.WriteError(rootWarning)
	if !out.Interactive {
		return true, nil
	}
	return out.Confirm(ctx, ui.Question{Composer: rootQuestion, Title: "Continue as root?"}, true)
}

// mayNeedPlugins is doRunComposer's $mayNeedPluginCommand: the command may be one a plugin or a script adds.
func mayNeedPlugins(input *Input, command string, found, root bool) bool {
	return !input.hasParameterOption([]string{"--version", "-V"}, false) &&
		(!found || command == "" || command == "list" || command == "help" || (command == "_complete" && !root))
}

// addScriptCommands adds the scripts as commands when the command may be one, or lists or runs them, as
// doRunComposer's $mayNeedScriptCommand does. Proxy commands run another command, which does that itself.
func (a *App) addScriptCommands(input *Input, out *ui.IO, env *Env, command string, found bool) error {
	may := mayNeedPlugins(input, command, found, isRoot()) ||
		command == "run-script" || (found && input.firstArgument() != command)
	if !may || slices.Contains(proxyCommands, command) {
		return nil
	}
	return a.registerScripts(out, readScriptManifest(env))
}

// clearSudoCredentials drops sudo's cached credentials, so nothing Pico runs can use sudo without a
// password, as Composer does.
func clearSudoCredentials(env *Env, root bool) {
	if root {
		if value, _ := env.Getenv("SUDO_UID"); phpjson.ToInt(value) != 0 {
			runQuietly("sudo", "-u", "#"+strconv.FormatInt(phpjson.ToInt(value), 10), "sudo", "-K")
		}
	}
	runQuietly("sudo", "-K")
}

// annotatedError is an error already reported to GitHub Actions with its file.
type annotatedError struct{ error }

func (e annotatedError) Unwrap() error { return e.error }

// annotateParsingError reports an invalid composer.json to GitHub Actions with its path and the line
// seld/jsonlint gives, as Composer does when it loads plugin commands.
func (a *App) annotateParsingError(out *ui.IO, env *Env, err error) error {
	var parsing *jsonfile.ParsingError
	if !errors.As(err, &parsing) || !githubActions(env) {
		return err
	}
	property := ""
	file, _ := composerconfig.ComposerFile(composerconfig.Env(env.Getenv))
	if resolved, ok := fsutil.Realpath(file); ok {
		property = "file=" + escapeProperty(resolved)
		if parsing.Lint != nil && parsing.Lint.Line != 0 {
			property += ",line=" + strconv.Itoa(parsing.Lint.Line)
		}
	}
	out.Write("::error " + property + "::" + escapeData(err.Error()))
	return annotatedError{err}
}

const (
	rootWarning  = " <pico-warning>!</pico-warning> Running Pico as root/super user is unsafe. See https://getcomposer.org/root"
	rootQuestion = " <pico-accent>?</pico-accent> Continue as root/super user? <pico-muted>(Y/n)</pico-muted> "
)

// isRoot and runQuietly are variables so tests can run the root checks as a normal user.
var (
	isRoot = func() bool {
		return os.Getuid() == 0
	}
	// runQuietly runs a command and ignores its output and failure, as Silencer::call('exec', ...) does.
	runQuietly = func(name string, args ...string) {
		path, err := exec.LookPath(name)
		if err != nil {
			return
		}
		_ = exec.Command(path, args...).Run() // #nosec G204 -- fixed sudo arguments.
	}
)

// isDocker is Platform::isDocker: container marker files, or Docker paths in the cgroup tables.
func isDocker() bool {
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv", "/var/run/.containerenv"} {
		if _, err := os.Stat(marker); err == nil {
			return true
		}
	}
	for _, table := range []string{"/proc/self/mountinfo", "/proc/1/cgroup"} {
		data, err := os.ReadFile(table)
		if err != nil {
			continue
		}
		if strings.Contains(string(data), "/var/lib/docker/") || strings.Contains(string(data), "/io.containerd.snapshotter") {
			return true
		}
	}
	return false
}

// tryProject loads the project as BaseCommand::initialize does before every command: a composer.json that
// is not valid JSON stops the command, while a missing or invalid one falls back to the global project in
// the home directory, whose errors are only reported in debug output. It loads nothing again when the
// command's plugins already loaded the project.
func (c *Context) tryProject() (*composerconfig.Project, error) {
	// The project already loaded for the command's plugins, as Composer keeps the one it loaded.
	if c.initLoaded {
		return nil, nil
	}
	factory := c.App.factory(c.IO, c.Env)
	cwd := getwd(c.Env)
	file, err := composerconfig.ComposerFile(composerconfig.Env(c.Env.Getenv))
	if err == nil {
		project, loadErr := factory.LoadProject(file, cwd, true)
		var parsing *jsonfile.ParsingError
		if loadErr == nil || errors.As(loadErr, &parsing) {
			return project, loadErr
		}
	}
	home, err := c.composerHome()
	if err != nil {
		return nil, err
	}
	// A failed global load is reported once, by globalPluginProject, as createGlobalComposer does.
	project, _ := factory.LoadProject(home+"/composer.json", home, true)
	return project, nil
}
