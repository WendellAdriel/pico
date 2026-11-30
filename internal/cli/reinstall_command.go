package cli

import (
	"errors"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/project"
)

// runReinstall is ReinstallCommand::execute.
func runReinstall(c *Context) error {
	in := c.Input
	c.IO.Wording = PicoWording
	applyEnvOptions(c)
	p, err := c.loadProject("reinstall", false, nil)
	if err != nil {
		return err
	}
	if err := c.commandEvent(p); err != nil {
		return err
	}
	preferSource, preferDist, err := preferredInstall(p.Config, in)
	if err != nil {
		return err
	}
	get := func(key string) bool { return phpjson.Truthy(configValue(p, key)) }
	opts := project.ReinstallOptions{
		InstallOptions: project.InstallOptions{
			PreferSource: preferSource, PreferDist: preferDist,
			DumpAutoloader: !in.OptionBool("no-autoloader"),
			Optimize:       in.OptionBool("optimize-autoloader") || get("optimize-autoloader"),
			Authoritative:  in.OptionBool("classmap-authoritative") || get("classmap-authoritative"),
			PlatformFilter: platformFilter(in),
			NoPlugins:      c.App.NoPlugins, NoScripts: c.App.NoScripts,
		},
		Packages: inputList(in.Argument("packages")),
		Types:    inputList(in.Option("type")),
	}
	if prefix, ok := in.Option("apcu-autoloader-prefix").(string); ok {
		opts.ApcuPrefix = &prefix
	}
	opts.Apcu = opts.ApcuPrefix != nil || in.OptionBool("apcu-autoloader") || get("apcu-autoloader")

	err = p.Reinstall(opts)
	if errors.Is(err, project.ErrNothingToReinstall) {
		return &ExitError{Code: 1}
	}
	return err
}
