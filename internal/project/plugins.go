package project

import (
	"encoding/json"
	"slices"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/install"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/script"
	"github.com/WendellAdriel/pico/internal/ui"
)

// PluginOptions are how a command loads plugins.
type PluginOptions struct {
	// Disabled is --no-plugins.
	Disabled bool
	// Argv is the command line, as Composer's Application sees it.
	Argv []string
	// Interactive lets Pico ask whether to trust a plugin.
	Interactive bool
}

// pluginTypes are the package types PluginManager loads.
var pluginTypes = []string{"composer-plugin", "composer-installer"}

// isPlugin reports whether pkg is a plugin that the bridge host would run: an allow-plugins rule may still
// stop it, but none disables it, and Pico does not handle it natively.
func isPlugin(pkg packages.Interface, allow any) bool {
	return slices.Contains(pluginTypes, pkg.Data().PackageType()) && pluginEnabled(allow, pkg.Name()) && !handledNatively(pkg)
}

// LoadPlugins starts the bridge host and activates the installed plugins when any would run, as
// Factory::createComposer does, then dispatches init. Plugin-free projects never start PHP.
func (p *Project) LoadPlugins(o PluginOptions) error {
	p.pluginRun = &o
	if o.Disabled {
		return nil
	}
	p.Repos.FileEvents = metadataEvents{p}
	found, err := p.installedPlugins()
	if err != nil || !found {
		return err
	}
	return p.startPlugins()
}

// installedPlugins reports whether a local or global installed package is a plugin the host would run.
func (p *Project) installedPlugins() (bool, error) {
	allow, err := p.Config.Get("allow-plugins", 0)
	if err != nil {
		return false, err
	}
	local, err := p.Local.Packages()
	if err != nil {
		return false, err
	}
	for _, pkg := range local {
		if isPlugin(pkg, allow) {
			return true, nil
		}
	}
	global, err := p.globalPlugins()
	return len(global) > 0, err
}

// globalPlugins are the plugins installed in COMPOSER_HOME, which load unless they are disabled.
func (p *Project) globalPlugins() ([]packages.Interface, error) {
	config, err := p.globalConfig()
	if config == nil || err != nil {
		return nil, err
	}
	allow, err := config.Get("allow-plugins", 0)
	if err != nil {
		return nil, err
	}
	vendor, err := config.Get("vendor-dir", 0)
	if err != nil {
		return nil, err
	}
	installed := repository.NewInstalledFilesystem(phpjson.ToString(vendor) + "/composer/installed.json")
	pkgs, err := installed.Packages()
	if err != nil {
		return nil, nil //nolint:nilerr // A broken global install leaves global plugins out, as Composer's catch does.
	}
	var plugins []packages.Interface
	for _, pkg := range pkgs {
		if isPlugin(pkg, allow) {
			plugins = append(plugins, pkg)
		}
	}
	return plugins, nil
}

// globalConfig is the global project's configuration, nil when COMPOSER_HOME has no composer.json.
func (p *Project) globalConfig() (*composerconfig.Config, error) {
	if p.GlobalProject == nil || p.Global {
		return nil, nil
	}
	global, err := p.GlobalProject()
	if global == nil || err != nil {
		return nil, nil //nolint:nilerr // Composer only reports a failed global project at -vvv.
	}
	return global.Config, nil
}

// startPlugins loads the installed plugins in the host and dispatches init.
func (p *Project) startPlugins() error {
	return p.loadPlugins(true)
}

// startPluginHost starts the host for a plugin the transaction installs, without loading the installed
// plugins: Composer loaded those, if any, when the command started.
func (p *Project) startPluginHost() error {
	return p.loadPlugins(false)
}

func (p *Project) loadPlugins(installed bool) error {
	if p.PluginsLoaded() {
		return nil
	}
	d, err := p.Scripts()
	if err != nil {
		return err
	}
	p.pluginCommands, err = p.scriptHost.LoadPlugins(d, script.PluginOptions{
		Argv: p.pluginArgv(), Global: p.Global, Installed: installed, Trust: p.trustPlugin, Apply: p.applyPluginChanges,
	})
	return err
}

// PluginCommands are the commands the loaded plugins provide.
func (p *Project) PluginCommands() []script.PluginCommand { return p.pluginCommands }

// RunPluginCommand runs a plugin command with the command line Pico got, and returns its exit code.
func (p *Project) RunPluginCommand(name string, argv []string, inProject bool) (int, error) {
	return p.scriptHost.RunCommand(p.scripts, name, argv, inProject)
}

// RegisteredPlugins are the plugin packages active for this command, none when no plugins loaded.
func (p *Project) RegisteredPlugins() ([]string, error) {
	if !p.PluginsLoaded() {
		return nil, nil
	}
	return p.scriptHost.RegisteredPlugins(p.scripts)
}

// PluginsLoaded reports whether the host runs plugins for this command.
func (p *Project) PluginsLoaded() bool {
	return p.scriptHost != nil && p.scripts != nil && p.scriptHost.Loaded(p.scripts)
}

// DeactivatePlugins deactivates the project's loaded plugins before the command loads the project again.
func (p *Project) DeactivatePlugins() error {
	if !p.PluginsLoaded() {
		return nil
	}
	return p.scriptHost.DeactivateInstalled(p.scripts)
}

// DispatchPlain dispatches an event without arguments, such as init when no host loaded plugins.
func (p *Project) DispatchPlain(name string) error {
	d, err := p.Scripts()
	if err != nil {
		return err
	}
	_, err = d.Dispatch(&script.Event{Name: name, DevMode: true, Data: func() (*script.EventData, error) {
		return &script.EventData{Kind: "plain"}, nil
	}})
	return err
}

// InputEvent dispatches a command or pre-command-run event (kind command or preCommandRun) and returns
// the input the plugins left, nil when no plugin listened.
func (p *Project) InputEvent(name, kind, command string, input any) (int, json.RawMessage, error) {
	d, err := p.Scripts()
	if err != nil {
		return 0, nil, err
	}
	var result json.RawMessage
	code, err := d.Dispatch(&script.Event{Name: name, DevMode: true, Operation: command,
		Data: func() (*script.EventData, error) {
			return &script.EventData{Kind: kind, Command: command, Input: input}, nil
		},
		OnEnd: func(r json.RawMessage) error {
			result = r
			return nil
		},
	})
	return code, result, err
}

// nativePlugin reports whether the installed package name is a plugin Pico runs natively.
func (p *Project) nativePlugin(name string) bool {
	local, err := p.Local.Packages()
	if err != nil {
		return false
	}
	for _, pkg := range local {
		if pkg.Name() == name {
			return handledNatively(pkg)
		}
	}
	return false
}

// pluginInstaller activates plugin packages in the host as the transaction installs them.
type pluginInstaller struct {
	p        *Project
	disabled bool
}

// Prepare implements install.PluginInstaller: a plugin that would not be allowed fails before it is placed.
func (i pluginInstaller) Prepare(pkg packages.Interface) error {
	if handledNatively(pkg) || i.disabled {
		return nil
	}
	_, err := i.p.trustPlugin(script.TrustRequest{Package: pkg.Name(), Optional: pluginOptional(pkg), Prompt: true})
	return err
}

// Activate implements install.PluginInstaller, starting the host for the first plugin of the command.
func (i pluginInstaller) Activate(local resolve.LocalRepository, pkg packages.Interface) error {
	if handledNatively(pkg) {
		return nil
	}
	if i.disabled {
		i.p.IO.Notify(ui.Normal, ui.Warning(`<warning>The "`+pkg.Name()+`" plugin was not loaded as plugins are disabled.</warning>`,
			"Plugin not loaded", ui.Escape(pkg.Name())+" is installed, but plugins are off for this install."))
		return nil
	}
	if err := i.p.startPluginHost(); err != nil {
		return err
	}
	installed, err := repository.CanonicalPackages(local)
	if err != nil {
		return err
	}
	return i.p.scriptHost.Register(i.p.scripts, dumpPackage(pkg), dumpAll(installed), i.p.pluginArgv())
}

// Deactivate implements install.PluginInstaller.
func (i pluginInstaller) Deactivate(pkg packages.Interface) error {
	if !i.p.PluginsLoaded() || handledNatively(pkg) {
		return nil
	}
	return i.p.scriptHost.Deactivate(i.p.scripts, dumpPackage(pkg))
}

// Uninstall implements install.PluginInstaller.
func (i pluginInstaller) Uninstall(pkg packages.Interface) error {
	if !i.p.PluginsLoaded() || handledNatively(pkg) {
		return nil
	}
	return i.p.scriptHost.Uninstall(i.p.scripts, dumpPackage(pkg))
}

func pluginOptional(pkg packages.Interface) bool {
	optional, _ := phpjson.Path(pkg.Data().Extra, "plugin-optional").(bool)
	return optional
}

// pluginInstallerFor is the manager's plugin side, nil under --no-plugins. With disabled, it installs
// plugins without activating them, as after Installer::disablePlugins().
func (p *Project) pluginInstallerFor(disabled bool) install.PluginInstaller {
	if p.pluginRun == nil || p.pluginRun.Disabled {
		return nil
	}
	return pluginInstaller{p: p, disabled: disabled}
}

func (p *Project) pluginArgv() []string {
	if p.pluginRun != nil && len(p.pluginRun.Argv) > 0 {
		return p.pluginRun.Argv
	}
	return []string{"composer", p.Command}
}
