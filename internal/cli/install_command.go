package cli

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/audit"
	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/install"
	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/ui"
)

// lockFileInvalid is Composer's Installer::ERROR_LOCK_FILE_INVALID, which a frozen install exits with.
const lockFileInvalid = 4

// runInstall is InstallCommand::execute.
func runInstall(c *Context) error {
	in, io := c.Input, c.IO
	io.Wording = PicoWording
	applyEnvOptions(c)
	// Composer's Application loads the project before the command runs, so its warnings come before these.
	warnDeprecated := func() {
		if in.OptionBool("dev") {
			io.Notify(ui.Normal, ui.Warning(`<warning>You are using the deprecated option "--dev". It has no effect and will be removed in a future version.</warning>`,
				"--dev does nothing", "Dev packages install by default. The option will be removed in a future version."))
		}
		if in.OptionBool("no-suggest") {
			io.Notify(ui.Normal, ui.Warning(`<warning>You are using the deprecated option "--no-suggest". It has no effect and will be removed in a future version.</warning>`,
				"--no-suggest does nothing", "Pico doesn't print suggestions here. The option will be removed in a future version."))
		}
	}
	if args := inputList(in.Argument("packages")); len(args) > 0 {
		warnDeprecated()
		joined := strings.Join(args, " ")
		io.Notify(ui.Normal, ui.Failure("<error>Invalid argument "+joined+`. Use "pico require `+joined+`" instead to add packages to your composer.json.</error>`,
			"install takes no package names", "install sets up what "+ui.Escape(ui.ManifestName())+" and "+ui.Escape(ui.LockName())+" already list. To add a package, require it.").
			WithTry(ui.Escape("pico require "+joined)))
		return &ExitError{Code: 1}
	}
	if in.OptionBool("no-install") {
		warnDeprecated()
		io.Notify(ui.Normal, ui.Failure(`<error>Invalid option "--no-install". Use "pico update --no-install" instead if you are trying to update the composer.lock file.</error>`,
			"install has no --no-install option", "To update "+ui.Escape(ui.LockName())+" without touching vendor/, run update with it.").WithTry("pico update --no-install"))
		return &ExitError{Code: 1}
	}

	frozen, offline := in.OptionBool("frozen"), offlineInstall(c)
	if offline && in.OptionBool("audit") {
		warnDeprecated()
		io.Notify(ui.Normal, ui.Failure("--audit needs the network, and --offline turns it off. Nothing was changed.\nInstall without --audit, then run \"pico audit\" with the network on.",
			"--audit needs the network", "An offline install cannot fetch security advisories, and Pico never skips an audit you asked for. Nothing was changed.").
			WithTry("<pico-name>pico install --frozen --offline</pico-name> <pico-muted>without --audit</pico-muted>",
				"<pico-name>pico audit</pico-name> <pico-muted>later, with the network on</pico-muted>"))
		return &ExitError{Code: 1}
	}
	if offline {
		// Every layer that reaches the network, scripts and plugins included, honors Composer's switch.
		if err := c.Env.Setenv("COMPOSER_DISABLE_NETWORK", "1"); err != nil {
			return err
		}
	}
	facts := c.platformProbe()
	p, err := c.loadProject("install", frozen, facts)
	warnDeprecated()
	if frozenErr := (*lock.FrozenError)(nil); errors.As(err, &frozenErr) {
		return &ExitError{Code: lockFileInvalid, Err: err}
	}
	if err != nil {
		return err
	}
	if offline && p.Lock.Source == lock.NeedsUpdate {
		// Without a lock the install would resolve and write one, and an offline install changes nothing first.
		io.Notify(ui.Normal, ui.Failure("--offline needs a lock file, and there is none. Nothing was changed.\nRun \"pico update\" with the network on, then install offline.",
			"--offline needs a lock file", "An offline install only installs what a lock file lists. Nothing was changed.").
			WithTry("<pico-name>pico update</pico-name> <pico-muted>with the network on, to write "+ui.Escape(ui.LockName())+"</pico-muted>"))
		return &ExitError{Code: 1}
	}
	if err := c.commandEvent(p); err != nil {
		return err
	}
	opts, err := installOptions(c, p)
	if err != nil {
		return err
	}
	opts.Offline = offline
	code, err := p.Install(opts)
	if frozenErr := (*lock.FrozenError)(nil); errors.As(err, &frozenErr) {
		return &ExitError{Code: lockFileInvalid, Err: err}
	}
	if offlineErr := (*install.OfflineError)(nil); errors.As(err, &offlineErr) {
		io.Notify(ui.Normal, offlineErr.Notice())
		return &ExitError{Code: 1}
	}
	if err != nil {
		return err
	}
	if code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}

// offlineInstall is install --offline, or PICO_OFFLINE for installs a script or CI job starts.
func offlineInstall(c *Context) bool {
	if _, defined := c.Command.Definition.option("offline"); defined && c.Input.OptionBool("offline") {
		return true
	}
	value, _ := c.Env.Getenv("PICO_OFFLINE")
	return c.Command.Name == "install" && phpjson.Truthy(value)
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
		NoBlocking: in.OptionBool("no-blocking") || in.OptionBool("no-security-blocking"),
		NoCooldown: in.OptionBool("no-cooldown"),
	}
	// createAuditConfig: install audits only with --audit, the other commands unless --no-audit.
	if in.hasOption("audit") {
		opts.Audit = in.OptionBool("audit")
		opts.ErrorOnAudit = opts.Audit
	} else {
		opts.Audit = !in.OptionBool("no-audit")
	}
	opts.AuditFormat = audit.FormatSummary
	if in.hasOption("audit-format") {
		opts.AuditFormat = in.OptionString("audit-format")
		if !slices.Contains(audit.Formats, opts.AuditFormat) {
			return project.InstallOptions{}, consoleErrorf("%s", audit.FormatError("audit-format").Error())
		}
	}
	if prefix, ok := in.Option("apcu-autoloader-prefix").(string); ok {
		opts.ApcuPrefix = &prefix
	}
	opts.Apcu = opts.ApcuPrefix != nil || in.OptionBool("apcu-autoloader") || get("apcu-autoloader")
	if opts.StrictPsr && !opts.Optimize && !opts.Authoritative {
		return project.InstallOptions{}, ui.Failure("--strict-psr-autoloader mode only works with optimized autoloader, use --optimize-autoloader or --classmap-authoritative if you want a strict return value.", "--strict-psr-autoloader needs an optimized autoloader", "Add --optimize-autoloader or --classmap-authoritative.").Err()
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
	p, err := c.openProject(command, file, frozen, facts)
	if err != nil {
		return p, err
	}
	return p, c.startPlugins(p)
}

// openProject is loadProjectFile without loading the plugins.
func (c *Context) openProject(command, file string, frozen bool, facts func() (*platform.Facts, error)) (*project.Project, error) {
	return c.openProjectIn(command, file, getwd(c.Env), frozen, facts)
}

// openProjectIn opens the project as if Pico ran in cwd. A project in COMPOSER_HOME is the global one, as
// Factory::createComposer decides.
func (c *Context) openProjectIn(command, file, cwd string, frozen bool, facts func() (*platform.Facts, error)) (*project.Project, error) {
	loaded, err := c.App.factory(c.IO, c.Env).LoadProject(file, cwd, true)
	if err != nil {
		return nil, err
	}
	opts := project.Options{
		Ctx: c.Ctx, IO: c.IO, Getenv: c.Env.Getenv, Environ: environOf(c.Env), Command: command, Frozen: frozen, PlatformFacts: facts,
		ScriptRun: c.scriptOptions(), Host: c.pluginHost(), GlobalProject: func() (*composerconfig.Project, error) { return c.globalProject(loaded.Config) },
		OpenProject: c.factoryProject(command), CreateConfig: c.createConfig,
	}
	if c.Env.DetachNotifications && c.Env.Executable != "" {
		opts.DetachNotifications = detachNotifications(c.Env.Executable, opts.Environ, notifyJob{File: file, Cwd: getwd(c.Env), Command: command})
	}
	p, err := project.Load(loaded, opts)
	if p != nil {
		c.loaded = append(c.loaded, p)
		p.Global = inComposerHome(loaded.Config, file)
	}
	return p, err
}

// factoryProject loads a composer.json for a plugin's Factory call, without plugins or a host of its own.
func (c *Context) factoryProject(command string) func(file, cwd string, full bool) (*project.Project, error) {
	return func(file, cwd string, full bool) (*project.Project, error) {
		loaded, err := c.App.factory(c.IO, c.Env).LoadProject(file, cwd, full)
		if err != nil {
			return nil, err
		}
		p, err := project.Load(loaded, project.Options{
			Ctx: c.Ctx, IO: c.IO, Getenv: c.Env.Getenv, Environ: environOf(c.Env), Command: command, ScriptRun: c.scriptOptions(),
			Partial: !full, OpenProject: c.factoryProject(command), CreateConfig: c.createConfig,
		})
		if err != nil {
			return nil, err
		}
		p.Global = inComposerHome(loaded.Config, file)
		return p, nil
	}
}

func (c *Context) createConfig(cwd string) (*composerconfig.Config, error) {
	return c.App.factory(c.IO, c.Env).CreateConfig(cwd)
}

// inComposerHome reports whether file is the global project's composer.json, as Factory::createComposer
// decides from the home setting of the config it loaded the project with.
func inComposerHome(config *composerconfig.Config, file string) bool {
	home, err := config.Get("home", 0)
	if err != nil {
		return false
	}
	dir, dirOK := fsutil.Realpath(filepath.Dir(file))
	real, homeOK := fsutil.Realpath(phpjson.ToString(home))
	return dirOK && homeOK && dir == real
}

// globalPluginProject loads the COMPOSER_HOME project and its plugins when there is no local project, as
// Factory::createGlobal does. It is nil when it fails to load, a missing composer.json included, which
// only shows in debug output.
func (c *Context) globalPluginProject(command string) *project.Project {
	c.initLoaded = true
	home, err := c.composerHome()
	if err != nil {
		return nil
	}
	p, err := c.openProjectIn(command, home+"/composer.json", home, false, nil)
	if err == nil {
		p.HostDir = getwd(c.Env)
		err = c.startPlugins(p)
	}
	if err != nil {
		c.IO.WriteErrorAt(ui.Debug, "Failed to initialize global composer: "+err.Error())
		return nil
	}
	return p
}

// composerHome is the home setting, where the global project lives.
func (c *Context) composerHome() (string, error) {
	config, err := c.App.factory(c.IO, c.Env).CreateConfig(getwd(c.Env))
	if err != nil {
		return "", err
	}
	home, err := config.Get("home", 0)
	return phpjson.ToString(home), err
}

// globalProject is the COMPOSER_HOME project whose plugins load with every project, nil without one. Its
// home comes from the config the project loaded with, as Factory::createGlobalComposer reads it.
func (c *Context) globalProject(config *composerconfig.Config) (*composerconfig.Project, error) {
	value, err := config.Get("home", 0)
	if err != nil {
		return nil, err
	}
	home := phpjson.ToString(value)
	file := home + "/composer.json"
	if !fsutil.Exists(file) {
		return nil, nil
	}
	return c.App.factory(c.IO, c.Env).LoadProject(file, home, false)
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
			return false, false, ui.Failure("--prefer-source can not be used together with --prefer-install", "--prefer-source and --prefer-install conflict", "Pass one of them.").Err()
		}
		if dist {
			return false, false, ui.Failure("--prefer-dist can not be used together with --prefer-install", "--prefer-dist and --prefer-install conflict", "Pass one of them.").Err()
		}
		switch install {
		case "dist":
			dist = true
		case "source":
			source = true
		case "auto":
			preferSource, preferDist = false, false
		default:
			return false, false, ui.Failure(`--prefer-install accepts one of "dist", "source" or "auto", got `+install, ui.Escape("Unknown --prefer-install value "+install), "Use dist, source or auto.").Err()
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
