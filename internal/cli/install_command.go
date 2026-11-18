package cli

import (
	"errors"
	"os"
	"strings"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/project"
)

// lockFileInvalid is Composer's Installer::ERROR_LOCK_FILE_INVALID, which a frozen install exits with.
const lockFileInvalid = 4

// runInstall is InstallCommand::execute.
func runInstall(c *Context) error {
	in, io := c.Input, c.IO
	io.Wording = PicoWording
	applyEnvOptions(c)
	if in.OptionBool("dev") {
		io.WriteError(`<warning>You are using the deprecated option "--dev". It has no effect and will be removed in a future version.</warning>`)
	}
	if in.OptionBool("no-suggest") {
		io.WriteError(`<warning>You are using the deprecated option "--no-suggest". It has no effect and will be removed in a future version.</warning>`)
	}
	if args := inputList(in.Argument("packages")); len(args) > 0 {
		joined := strings.Join(args, " ")
		io.WriteError("<error>Invalid argument " + joined + `. Use "pico require ` + joined + `" instead to add packages to your composer.json.</error>`)
		return &ExitError{Code: 1}
	}
	if in.OptionBool("audit") {
		return errors.New("Pico cannot run security audits yet. Run the install without --audit.")
	}
	if in.OptionBool("no-install") {
		io.WriteError(`<error>Invalid option "--no-install". Use "pico update --no-install" instead if you are trying to update the composer.lock file.</error>`)
		return &ExitError{Code: 1}
	}

	frozen := in.OptionBool("frozen")
	facts := project.StartPlatformProbe(c.Ctx, environOf(c.Env), c.Env.Getenv)
	p, err := c.loadProject("install", frozen, facts)
	if frozenErr := (*lock.FrozenError)(nil); errors.As(err, &frozenErr) {
		return &ExitError{Code: lockFileInvalid, Err: err}
	}
	if err != nil {
		return err
	}
	opts, err := installOptions(c, p)
	if err != nil {
		return err
	}
	code, err := p.Install(opts)
	if frozenErr := (*lock.FrozenError)(nil); errors.As(err, &frozenErr) {
		return &ExitError{Code: lockFileInvalid, Err: err}
	}
	if err != nil {
		return err
	}
	if code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}

// installOptions reads the switches install and update share, as their execute methods pass them to the Installer.
func installOptions(c *Context, p *project.Project) (project.InstallOptions, error) {
	in := c.Input
	preferSource, preferDist, err := preferredInstall(p.Config, in)
	if err != nil {
		return project.InstallOptions{}, err
	}
	get := func(key string) bool {
		value, _ := p.Config.Get(key, 0)
		return phpjson.Truthy(value)
	}
	opts := project.InstallOptions{
		DevMode: !in.OptionBool("no-dev"), DryRun: in.OptionBool("dry-run"), DownloadOnly: in.OptionBool("download-only"),
		Verbose: in.OptionBool("verbose"), PreferSource: preferSource, PreferDist: preferDist,
		DumpAutoloader: !in.OptionBool("no-autoloader"),
		Optimize:       in.OptionBool("optimize-autoloader") || get("optimize-autoloader"),
		Authoritative:  in.OptionBool("classmap-authoritative") || get("classmap-authoritative"),
		StrictPsr:      in.OptionBool("strict-psr-autoloader") || get("strict-psr-autoloader"),
		PlatformFilter: platformFilter(in),
		NoPlugins:      c.App.NoPlugins, NoScripts: c.App.NoScripts,
	}
	if prefix, ok := in.Option("apcu-autoloader-prefix").(string); ok {
		opts.ApcuPrefix = &prefix
	}
	opts.Apcu = opts.ApcuPrefix != nil || in.OptionBool("apcu-autoloader") || get("apcu-autoloader")
	if opts.StrictPsr && !opts.Optimize && !opts.Authoritative {
		return project.InstallOptions{}, errors.New("--strict-psr-autoloader mode only works with optimized autoloader, use --optimize-autoloader or --classmap-authoritative if you want a strict return value.")
	}
	return opts, nil
}

// loadProject is requireComposer: the project in the working directory, or an error without one.
func (c *Context) loadProject(command string, frozen bool, facts func() (*platform.Facts, error)) (*project.Project, error) {
	file, err := composerconfig.ComposerFile(composerconfig.Env(c.Env.Getenv))
	if err != nil {
		return nil, err
	}
	return c.loadProjectFile(command, file, frozen, facts)
}

// loadProjectFile is Factory::create for the project whose composer.json is file.
func (c *Context) loadProjectFile(command, file string, frozen bool, facts func() (*platform.Facts, error)) (*project.Project, error) {
	loaded, err := c.App.factory(c.IO, c.Env).LoadProject(file, getwd(c.Env), true)
	if err != nil {
		return nil, err
	}
	opts := project.Options{
		Ctx: c.Ctx, IO: c.IO, Getenv: c.Env.Getenv, Environ: environOf(c.Env), Command: command, Frozen: frozen, PlatformFacts: facts,
	}
	if c.Env.DetachNotifications && c.Env.Executable != "" {
		opts.DetachNotifications = detachNotifications(c.Env.Executable, opts.Environ, notifyJob{File: file, Cwd: getwd(c.Env), Command: command})
	}
	return project.Load(loaded, opts)
}

// environOf is the environment child processes start with.
func environOf(env *Env) []string {
	if env.Environ == nil {
		return os.Environ()
	}
	return env.Environ()
}

// preferredInstall is BaseCommand::getPreferredInstallOptions.
func preferredInstall(config *composerconfig.Config, in *Input) (preferSource, preferDist bool, err error) {
	setting, err := config.Get("preferred-install", 0)
	if err != nil {
		return false, false, err
	}
	switch setting {
	case "source":
		preferSource = true
	case "dist":
		preferDist = true
	}
	source, dist := in.OptionBool("prefer-source"), in.OptionBool("prefer-dist")
	if install, ok := in.Option("prefer-install").(string); ok {
		if source {
			return false, false, errors.New("--prefer-source can not be used together with --prefer-install")
		}
		if dist {
			return false, false, errors.New("--prefer-dist can not be used together with --prefer-install")
		}
		switch install {
		case "dist":
			dist = true
		case "source":
			source = true
		case "auto":
			preferSource, preferDist = false, false
		default:
			return false, false, errors.New(`--prefer-install accepts one of "dist", "source" or "auto", got ` + install)
		}
	}
	if source || dist {
		return source, dist, nil
	}
	return preferSource, preferDist, nil
}

// platformFilter is BaseCommand::getPlatformRequirementFilter.
func platformFilter(in *Input) platform.Filter {
	if in.OptionBool("ignore-platform-reqs") {
		return platform.IgnoreAll()
	}
	if ignores := inputList(in.Option("ignore-platform-req")); len(ignores) > 0 {
		return platform.IgnoreList(ignores)
	}
	return platform.IgnoreNothing()
}

func inputList(value any) []string {
	switch list := value.(type) {
	case []string:
		return list
	case []any:
		var out []string
		for _, item := range list {
			out = append(out, phpjson.ToString(item))
		}
		return out
	}
	return nil
}
