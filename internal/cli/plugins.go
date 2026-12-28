package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/install"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/script"
	"github.com/WendellAdriel/pico/internal/ui"
)

// pluginHost is the command's bridge host, shared by every project the command loads.
func (c *Context) pluginHost() *script.Host {
	if c.host == nil {
		c.host = &script.Host{NestedInstall: c.nestedInstall, ExitCode: &c.App.phpExitCode}
	}
	return c.host
}

// nestedInstall runs the install a plugin started, as Composer runs the Installer a plugin creates or
// clones: for a project loaded again, with its own host, and the plugin's settings over the command's options.
func (c *Context) nestedInstall(settings script.InstallerSettings) (int, error) {
	held := ""
	if c.pluginProject != nil {
		held = c.pluginProject.HeldProjectLock()
	}
	nested := &Context{Ctx: install.WithHeldLock(c.Ctx, held), IO: c.IO, Input: c.Input, App: c.App, Env: c.Env,
		Command: c.Command, initialized: true}
	defer func() {
		for _, loaded := range nested.loaded {
			_ = loaded.Close()
		}
	}()
	file, err := composerconfig.ComposerFile(composerconfig.Env(c.Env.Getenv))
	if err != nil {
		return 0, err
	}
	// The plugin created its Composer already, which printed what loading the project prints.
	verbosity := c.IO.Verbosity
	c.IO.Verbosity = ui.Quiet
	p, err := nested.openProject(c.Command.Name, file, false, c.platformProbe())
	c.IO.Verbosity = verbosity
	if err == nil {
		err = nested.startPlugins(p)
	}
	if err != nil {
		return 0, err
	}
	base, err := installOptions(nested, p)
	if err != nil {
		return 0, err
	}
	opts, update, err := p.NestedOptions(base, settings)
	if err != nil {
		return 0, err
	}
	var code int
	if update != nil {
		code, err = p.Update(opts, *update)
	} else {
		code, err = p.Install(opts)
	}
	if err == nil && c.pluginProject != nil {
		c.pluginProject.AdoptInstall(p)
	}
	return code, err
}

// startPlugins loads the project's plugins, as Application::doRun does. The first project of a command
// then dispatches pre-command-run, as BaseCommand::initialize does, and its input changes apply.
func (c *Context) startPlugins(p *project.Project) error {
	err := p.LoadPlugins(project.PluginOptions{
		Disabled: c.App.NoPlugins, Argv: append([]string{"composer"}, c.Input.tokens...), Interactive: c.IO.Interactive,
	})
	if err != nil {
		return err
	}
	if !p.PluginsLoaded() {
		if err := p.DispatchPlain("init"); err != nil {
			return err
		}
	}
	if err := p.PurgePackages(); err != nil {
		return err
	}
	c.pluginProject = p
	if c.initialized {
		return nil
	}
	c.initialized = true
	return c.inputEvent(p, "pre-command-run", "preCommandRun")
}

// initialized runs BaseCommand::initialize for a command that does not load the project, which Composer
// still creates, loading its plugins. A project that fails to load is skipped, as tryComposer does.
func initialized(run func(*Context) error) func(*Context) error {
	return func(c *Context) error {
		file, err := composerconfig.ComposerFile(composerconfig.Env(c.Env.Getenv))
		if err == nil && fsutil.Exists(file) {
			// Only the load speaks Pico's words; these commands print config values as they are.
			wording := c.IO.Wording
			c.IO.Wording = PicoWording
			_, err := c.loadProjectFile(c.Command.Name, file, false, nil)
			c.initLoaded = err == nil
			c.IO.Wording = wording
		}
		return run(c)
	}
}

// symfonyCommands are the commands that are not Composer's BaseCommand, so they initialize nothing.
var symfonyCommands = []string{"list", "help", "_complete", "completion"}

// initializeOutsideProject runs BaseCommand::initialize for a built-in command outside a project: the
// global Composer loads its plugins, which hear pre-command-run. With --no-plugins it still loads, so its
// root version notice prints and its scripts hear init and pre-command-run. self-update loads none.
func (c *Context) initializeOutsideProject() error {
	name := c.Command.Name
	builtIn := slices.ContainsFunc(composerCommands, func(command Command) bool { return command.Name == name })
	if !builtIn || slices.Contains(symfonyCommands, name) || name == "self-update" || c.initialized {
		return nil
	}
	if file, err := composerconfig.ComposerFile(composerconfig.Env(c.Env.Getenv)); err == nil && fsutil.Exists(file) {
		return nil
	}
	if c.pluginProject != nil {
		// The global project loaded for plugin commands, which has not heard pre-command-run yet.
		c.initialized = true
		return c.inputEvent(c.pluginProject, "pre-command-run", "preCommandRun")
	}
	wording := c.IO.Wording
	c.IO.Wording = PicoWording
	c.globalPluginProject(name)
	c.IO.Wording = wording
	return nil
}

// addPluginCommands loads the project's plugins and adds their commands, as doRunComposer does. A project
// that fails to load adds none, as getComposer(false) does, and the command that runs takes it over.
func (a *App) addPluginCommands(ctx context.Context, input *Input, out *ui.IO, env *Env, command string, found bool) error {
	if a.NoPlugins || !mayNeedPlugins(input, command, found, isRoot()) {
		return nil
	}
	file, err := composerconfig.ComposerFile(composerconfig.Env(env.Getenv))
	if err != nil {
		return nil //nolint:nilerr // The command that runs reports the error.
	}
	// Shell completion loads the project with a NullIO.
	projectIO := out
	if command == "_complete" {
		projectIO = &ui.IO{Out: io.Discard, Err: io.Discard, Verbosity: ui.Quiet}
	}
	if name := input.firstArgument(); !found && name != "" && drawsReports(out) {
		// A plugin prints as it activates, so a command Pico doesn't know yet, likely a plugin's, has its header ready.
		out.PendHeader(ui.Header("pico", name, ""))
	}
	// pre-command-run waits for the command that runs.
	c := &Context{Ctx: ctx, IO: projectIO, Input: input, App: a, Env: env, Command: &Command{Name: command}, initialized: true}
	wording := projectIO.Wording
	projectIO.Wording = PicoWording
	var p *project.Project
	if fsutil.Exists(file) {
		p, err = c.loadProjectFile(command, file, false, nil)
	} else {
		p = c.globalPluginProject(command)
	}
	projectIO.Wording = wording
	if err != nil || p == nil {
		for _, loaded := range c.loaded {
			_ = loaded.Close()
		}
		return nil
	}
	a.preloaded = c
	for _, pc := range p.PluginCommands() {
		if _, taken := a.registry.byName[pc.Name]; taken {
			out.Notify(ui.Normal, ui.Warning("<warning>Plugin command "+pc.Name+" ("+pc.Class+") would override a Composer command and has been skipped</warning>",
				"Plugin command "+ui.Escape(pc.Name)+" skipped", "Pico already has a command with that name."))
			continue
		}
		a.registry.add(pluginCommand(pc))
	}
	return nil
}

// pluginCommand runs a plugin's command in the host, which dispatches its pre-command-run itself.
func pluginCommand(pc script.PluginCommand) *Command {
	name := pc.Name
	return &Command{
		Name: name, Aliases: pc.Aliases, Description: pc.Description, Help: pc.Help, Usages: pc.Usages, Hidden: pc.Hidden,
		Definition: pluginDefinition(pc), ignoreValidation: true,
		Run: func(c *Context) error {
			c.initialized = true
			p := c.project
			file, missing := c.missingComposerFile()
			if missing {
				// Outside a project, BaseCommand::initialize creates the global Composer again, with its own plugins.
				global := &Context{Ctx: c.Ctx, IO: c.IO, Input: c.Input, App: c.App, Env: c.Env, Command: c.Command, initialized: true}
				defer func() {
					for _, loaded := range global.loaded {
						_ = loaded.Close()
					}
				}()
				if again := global.globalPluginProject(name); again != nil {
					p = again
				}
			}
			if drawsReports(c.IO) {
				c.IO.WriteHeader(ui.Header("pico", name, ""))
			}
			code, err := p.RunPluginCommand(name, append([]string{"composer"}, c.Input.tokens...), !missing)
			if errors.Is(err, script.ErrMissingProject) {
				_, err = c.App.factory(c.IO, c.Env).LoadProject(file, getwd(c.Env), true)
			}
			if err != nil {
				return err
			}
			if code != 0 {
				return &ExitError{Code: code}
			}
			return nil
		},
	}
}

// pluginDefinition is the arguments and options a command the PHP host describes takes.
func pluginDefinition(pc script.PluginCommand) Definition {
	var definition Definition
	for _, a := range pc.Definition.Arguments {
		definition.Arguments = append(definition.Arguments, Argument{Name: a.Name, Required: a.Required, Array: a.Array,
			Description: a.Description, Default: pluginDefault(a.Default)})
	}
	for _, o := range pc.Definition.Options {
		definition.Options = append(definition.Options, Option{Name: o.Name, Shortcut: o.Shortcut, AcceptValue: o.AcceptValue,
			ValueRequired: o.ValueRequired, Array: o.Array, Negatable: o.Negatable, Description: o.Description, Default: pluginDefault(o.Default)})
	}
	return definition
}

// missingComposerFile is the project's composer.json, and whether it is missing, so plugins came from the
// global project.
func (c *Context) missingComposerFile() (string, bool) {
	file, err := composerconfig.ComposerFile(composerconfig.Env(c.Env.Getenv))
	return file, err == nil && !fsutil.Exists(file)
}

// reloadProject deactivates the plugins of the project loaded last, as require and remove do before
// resetComposer, and loads the project again.
func (c *Context) reloadProject(command string, facts func() (*platform.Facts, error)) (*project.Project, error) {
	if c.pluginProject != nil {
		if err := c.pluginProject.DeactivatePlugins(); err != nil {
			return nil, err
		}
	}
	return c.loadProject(command, false, facts)
}

// commandEvent dispatches the command event, as the commands that announce themselves to plugins do.
func (c *Context) commandEvent(p *project.Project) error {
	_, err := c.commandEventCode(p)
	return err
}

// commandEventCode is commandEvent for the commands that exit with the listeners' highest code.
func (c *Context) commandEventCode(p *project.Project) (int, error) {
	return c.dispatchInput(p, "command", "command")
}

func (c *Context) inputEvent(p *project.Project, name, kind string) error {
	_, err := c.dispatchInput(p, name, kind)
	return err
}

func (c *Context) dispatchInput(p *project.Project, name, kind string) (int, error) {
	code, result, err := p.InputEvent(name, kind, c.Command.Name, c.Input.pluginInput(c.IO.Interactive))
	if err != nil || result == nil {
		return code, err
	}
	var changed struct {
		Input *struct {
			Arguments   map[string]json.RawMessage `json:"arguments"`
			Options     map[string]json.RawMessage `json:"options"`
			Interactive bool                       `json:"interactive"`
		} `json:"input"`
	}
	if err := json.Unmarshal(result, &changed); err != nil || changed.Input == nil {
		return code, err
	}
	for name, raw := range changed.Input.Arguments {
		if value, ok := inputValue(raw); ok {
			c.Input.arguments[name] = value
		}
	}
	for name, raw := range changed.Input.Options {
		if value, ok := inputValue(raw); ok {
			c.Input.setOption(name, value)
		}
	}
	c.IO.Interactive = changed.Input.Interactive
	return code, nil
}

// inputValue converts a Symfony input value to Input's types: nil, a bool, a string or a []string.
func inputValue(raw json.RawMessage) (any, bool) {
	value, err := phpjson.Decode(raw, true)
	if err != nil {
		return nil, false
	}
	switch v := value.(type) {
	case nil, bool, string:
		return v, true
	case *phpjson.Array:
		list := make([]string, 0, v.Len())
		for _, item := range v.Values() {
			list = append(list, phpjson.ToString(item))
		}
		return list, true
	}
	return phpjson.ToString(value), true
}

// pluginInput describes the input for the host: the definition and the values the user gave.
func (in *Input) pluginInput(interactive bool) map[string]any {
	arguments := make([]map[string]any, 0, len(in.definition.Arguments))
	for _, a := range in.definition.Arguments {
		argument := map[string]any{"name": a.Name, "required": a.Required, "array": a.Array, "default": a.Default}
		if value, ok := in.arguments[a.Name]; ok {
			argument["value"] = value
		}
		arguments = append(arguments, argument)
	}
	options := make([]map[string]any, 0, len(in.definition.Options))
	for _, o := range in.definition.Options {
		option := map[string]any{
			"name": o.Name, "shortcut": o.Shortcut, "acceptValue": o.AcceptValue, "valueRequired": o.ValueRequired,
			"array": o.Array, "negatable": o.Negatable, "default": o.Default,
		}
		if value, ok := in.options[o.Name]; ok {
			option["value"] = value
		}
		options = append(options, option)
	}
	return map[string]any{"arguments": arguments, "options": options, "interactive": interactive}
}

// pluginDefault is a plugin's PHP default as a definition holds it: nil, a bool, a string or a []string as
// Pico's own commands have them, and any other value, such as a number or another array, as a phpValue.
func pluginDefault(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	value, err := phpjson.Decode(raw, true)
	if err != nil {
		return nil
	}
	switch v := value.(type) {
	case nil, bool, string:
		return v
	case *phpjson.Array:
		if values, ok := stringItems(v); ok {
			return values
		}
	}
	return phpValue{value: value, raw: raw}
}

func stringItems(a *phpjson.Array) ([]string, bool) {
	if !a.IsList() {
		return nil, false
	}
	values := make([]string, 0, a.Len())
	for _, item := range a.Values() {
		text, ok := item.(string)
		if !ok {
			return nil, false
		}
		values = append(values, text)
	}
	return values, true
}

// phpValue is a plugin default Pico's commands never have: a number, or an array other than a list of
// strings. raw is what the host sent, which keeps a float's zero fraction.
type phpValue struct {
	value any
	raw   json.RawMessage
}

// MarshalJSON sends the default back to the host as it came.
func (v phpValue) MarshalJSON() ([]byte, error) { return v.raw, nil }
