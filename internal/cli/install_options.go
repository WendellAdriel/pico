package cli

import (
	"slices"

	"github.com/WendellAdriel/pico/internal/audit"
	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/ui"
)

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
