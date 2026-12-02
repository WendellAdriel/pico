package cli

import (
	"strconv"
	"time"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/ui"
)

// runDumpAutoload is DumpAutoloadCommand::execute.
func runDumpAutoload(c *Context) error {
	in, io := c.Input, c.IO
	io.Wording = PicoWording
	started := time.Now()
	applyEnvOptions(c)
	facts := project.StartPlatformProbe(c.Ctx, environOf(c.Env), c.Env.Getenv)
	p, err := c.loadProject("dump-autoload", false, facts)
	if err != nil {
		return err
	}
	var view *reportView
	if drawsReports(io) {
		view = startReport(c, "dump-autoload", vendorPath(c, p, "autoload.php"))
	}
	if err := c.commandEvent(p); err != nil {
		return err
	}
	get := func(key string) bool { return phpjson.Truthy(configValue(p, key)) }
	opts := project.DumpOptions{
		InstallOptions: project.InstallOptions{
			DryRun:         in.OptionBool("dry-run"),
			Optimize:       in.OptionBool("optimize") || get("optimize-autoloader"),
			Authoritative:  in.OptionBool("classmap-authoritative") || get("classmap-authoritative"),
			StrictPsr:      in.OptionBool("strict-psr") || get("strict-psr-autoloader"),
			PlatformFilter: platformFilter(in),
			NoPlugins:      c.App.NoPlugins, NoScripts: c.App.NoScripts,
		},
		StrictAmbiguous: in.OptionBool("strict-ambiguous"),
	}
	if prefix, ok := in.Option("apcu-prefix").(string); ok {
		opts.ApcuPrefix = &prefix
	}
	opts.Apcu = opts.ApcuPrefix != nil || in.OptionBool("apcu") || get("apcu-autoloader")

	missing, err := p.MissingInstalls()
	if err != nil {
		return err
	}
	if missing {
		// Composer prints this on stdout, which Pico's wording does not rewrite, so it is worded here. A
		// drawn command shows the card with its steps instead.
		notice := ui.Warning(PicoWording(`<warning>Not all dependencies are installed. Make sure to run a "composer install" to install missing dependencies</warning>`),
			"Some packages aren't installed", "The autoloader only covers what's in vendor/.").WithTry("pico install")
		if view != nil {
			io.Notify(ui.Normal, notice)
		} else {
			io.Write(notice.Composer)
		}
	}
	if opts.StrictPsr && !opts.Optimize && !opts.Authoritative {
		return ui.Failure("--strict-psr mode only works with optimized autoloader, use --optimize or --classmap-authoritative if you want a strict return value.", "--strict-psr needs an optimized autoloader", "Add --optimize or --classmap-authoritative.").WithTry("pico dump-autoload --optimize --strict-psr").Err()
	}
	if opts.StrictAmbiguous && !opts.Optimize && !opts.Authoritative {
		return ui.Failure("--strict-ambiguous mode only works with optimized autoloader, use --optimize or --classmap-authoritative if you want a strict return value.", "--strict-ambiguous needs an optimized autoloader", "Add --optimize or --classmap-authoritative.").WithTry("pico dump-autoload --optimize --strict-ambiguous").Err()
	}
	switch {
	case view != nil:
	case opts.Authoritative:
		io.Write("<info>Generating optimized autoload files (authoritative)</info>")
	case opts.Optimize:
		io.Write("<info>Generating optimized autoload files</info>")
	default:
		io.Write("<info>Generating autoload files</info>")
	}
	if in.OptionBool("no-dev") {
		devMode := false
		opts.DevMode = &devMode
	}
	if in.OptionBool("dev") {
		if in.OptionBool("no-dev") {
			return ui.Failure("You can not use both --no-dev and --dev as they conflict with each other.", "--dev and --no-dev conflict", "Pass one of them.").Err()
		}
		devMode := true
		opts.DevMode = &devMode
	}

	classMap, err := p.DumpAutoload(opts)
	if err != nil {
		return err
	}
	classes := strconv.Itoa(classMap.Count())
	switch {
	case view != nil:
		drawAutoloader(view, opts, classMap.Count(), time.Since(started), checkMark(io))
	case opts.Authoritative:
		io.Write("<info>Generated optimized autoload files (authoritative) containing " + classes + " classes</info>")
	case opts.Optimize:
		io.Write("<info>Generated optimized autoload files containing " + classes + " classes</info>")
	default:
		io.Write("<info>Generated autoload files</info>")
	}

	if missing || opts.StrictPsr && len(classMap.PsrViolations()) > 0 {
		return &ExitError{Code: 1}
	}
	if opts.StrictAmbiguous && classMap.HasAmbiguities(false) {
		return &ExitError{Code: 2}
	}
	return nil
}

// drawAutoloader draws the autoloader dump-autoload generated: its class map, mode and dev packages.
func drawAutoloader(view *reportView, opts project.DumpOptions, classes int, elapsed time.Duration, mark string) {
	mode := "not optimized"
	switch {
	case opts.Authoritative:
		mode = "optimized, authoritative"
	case opts.Optimize:
		mode = "optimized"
	}
	dev := "included"
	if opts.DevMode != nil && !*opts.DevMode {
		dev = "left out"
	}
	mapped := strconv.Itoa(classes) + " classes"
	if classes == 1 {
		mapped = "1 class"
	}
	view.section("Autoloader", []reportRow{
		{cells: []string{"<pico-name>class map</pico-name>", mapped}},
		{cells: []string{"<pico-name>mode</pico-name>", ui.Escape(mode)}},
		{cells: []string{"<pico-name>dev packages</pico-name>", dev}},
	})
	title := "Autoloader generated"
	if opts.DryRun {
		title = "Autoloader checked, nothing written"
	}
	view.addSummary(badge("pico-success", mark+" "+title), badge("pico-muted", ui.FormatElapsed(elapsed)))
	if !opts.Optimize && !opts.Authoritative {
		view.card(ui.Card{Tone: ui.ToneNote, Title: "Faster autoloading in production", Try: []string{"pico dump-autoload --optimize --no-dev"}})
	}
	view.flush()
}
