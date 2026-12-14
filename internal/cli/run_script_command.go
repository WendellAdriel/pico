package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/manifest"
	"github.com/WendellAdriel/pico/internal/manifestname"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/script"
	"github.com/WendellAdriel/pico/internal/ui"
)

// scriptEventNames are Composer's ScriptEvents, which run-script runs and script commands never shadow.
var scriptEventNames = []string{
	"pre-install-cmd", "post-install-cmd", "pre-update-cmd", "post-update-cmd", "pre-status-cmd", "post-status-cmd",
	"pre-autoload-dump", "post-autoload-dump", "post-root-package-install", "post-create-project-cmd",
	"pre-archive-cmd", "post-archive-cmd",
}

// hookNames are the events a project's scripts can hook besides scriptEventNames: Composer's package,
// installer and plugin events. run-script --list draws them with the event hooks.
var hookNames = []string{
	"pre-package-install", "post-package-install", "pre-package-update", "post-package-update",
	"pre-package-uninstall", "post-package-uninstall", "pre-operations-exec", "pre-pool-create",
	"init", "command", "pre-command-run", "pre-file-download", "post-file-download",
}

// isScriptEvent is defined('Composer\Script\ScriptEvents::'.str_replace('-', '_', strtoupper($name))).
func isScriptEvent(name string) bool {
	constant := strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
	for _, event := range scriptEventNames {
		if strings.ToUpper(strings.ReplaceAll(event, "-", "_")) == constant {
			return true
		}
	}
	return false
}

// scriptProject is requireComposer for the commands that run scripts, loaded once.
func (c *Context) scriptProject() (*project.Project, error) {
	if c.project != nil {
		// BaseCommand::initialize dispatches pre-command-run once the command is known.
		if c.preloadedProject && !c.initialized {
			c.initialized = true
			return c.project, c.inputEvent(c.project, "pre-command-run", "preCommandRun")
		}
		return c.project, nil
	}
	p, err := c.loadProject(c.Command.Name, false, nil)
	c.project = p
	return p, err
}

// scriptOptions is how scripts run in this command.
func (c *Context) scriptOptions() project.ScriptOptions {
	pico := c.Env.Executable
	if resolved, err := filepath.EvalSymlinks(pico); err == nil {
		pico = resolved
	}
	retry := ""
	if c.Command.Name != "run-script" {
		retry = "pico " + c.Input.String() + " --no-scripts"
	}
	return project.ScriptOptions{
		Pico: pico, Stdin: c.Env.Stdin, Stdout: c.Env.Stdout, Stderr: c.Env.Stderr,
		Interactive: c.IO.Interactive, Terminal: c.Env.StdoutTerminal, NoScripts: c.App.NoScripts, Retry: retry,
	}
}

// runRunScript is RunScriptCommand: interact, then list the scripts or dispatch one.
func runRunScript(c *Context) error {
	c.IO.Wording = PicoWording
	if c.IO.Interactive && c.Input.Argument("script") == nil && !c.Input.OptionBool("list") {
		if err := c.selectScript(); err != nil {
			return err
		}
	}
	if c.Input.OptionBool("list") {
		return c.listScripts()
	}
	name, ok := c.Input.Argument("script").(string)
	if !ok {
		return consoleErrorf(`Missing required argument "script"`).titled("Name the script to run", "Run <pico-name>pico run-script --list</pico-name> to see them.")
	}
	if !slices.Contains(scriptEventNames, name) && isScriptEvent(name) {
		return consoleErrorf(`Script "%s" cannot be run with this command`, name).
			titled(ui.Escape(name)+" is a lifecycle event", "Run <pico-name>pico run-script "+ui.Escape(strings.ToLower(strings.ReplaceAll(name, "_", "-")))+"</pico-name> to run its scripts.")
	}
	p, err := c.scriptProject()
	if err != nil {
		return err
	}
	d, err := p.Scripts()
	if err != nil {
		return err
	}
	devMode := c.Input.OptionBool("dev") || !c.Input.OptionBool("no-dev")
	if !d.HasListeners(name) {
		return consoleErrorf(`Script "%s" is not defined in this package`, name).
			titled("No script named "+ui.Escape(name), "Run <pico-name>pico run-script --list</pico-name> to see the scripts "+ui.Escape(ui.ManifestName())+" defines.")
	}
	if timeout, set := c.Input.Option("timeout").(string); set {
		if !digits.MatchString(timeout) {
			return consoleErrorf("Timeout value must be numeric and positive if defined, or 0 for forever").
				titled("--timeout takes a number of seconds", "Use 0 to let the script run without a limit.")
		}
		_, _ = fmt.Sscan(timeout, &d.Timeout)
	}
	d.Env.Set("COMPOSER_DEV_MODE", script.DevModeValue(devMode))
	return c.runDrawn(name, func() (int, error) {
		return d.Dispatch(&script.Event{Name: name, DevMode: devMode, Args: inputList(c.Input.Argument("args"))})
	})
}

// runDrawn runs a script between its header and a summary line on a color terminal, and plainly elsewhere.
func (c *Context) runDrawn(name string, run func() (int, error)) error {
	if !drawsReports(c.IO) {
		return scriptResult(run())
	}
	detail := name
	if c.Command.Name == name {
		detail = ""
	}
	view := startReport(c, c.Command.Name, detail)
	started := time.Now()
	code, err := run()
	if err == nil && code == 0 {
		view.addSummary(badge("pico-success", checkMark(c.IO)+" "+name+" finished"), badge("pico-muted", ui.FormatElapsed(time.Since(started))))
		view.flush()
	}
	return scriptResult(code, err)
}

var digits = lazyregexp.New(`^[0-9]+$`)

// scriptResult turns the dispatch's exit code into the command's.
func scriptResult(code int, err error) error {
	if err != nil {
		return err
	}
	if code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}

// scriptRows lists the root scripts with the description of the command each name finds, as getScripts does.
func (c *Context) scriptRows() ([][2]string, error) {
	p, err := c.scriptProject()
	if err != nil {
		return nil, err
	}
	scripts := p.Root.Data().Scripts
	if scripts == nil {
		return nil, nil
	}
	d, err := p.Scripts()
	if err != nil {
		return nil, err
	}
	c.App.registry.wording()
	rows := make([][2]string, 0, scripts.Len())
	for _, key := range scripts.Keys() {
		name := key.String()
		description := ""
		if command, err := c.App.registry.find(name, c.App.width); err == nil {
			if description, err = commandDescription(d, command); err != nil {
				return nil, err
			}
		}
		rows = append(rows, [2]string{name, description})
	}
	return rows, nil
}

// commandDescription is a command's description, the one a script's command class sets included.
func commandDescription(d *script.Dispatcher, command *Command) (string, error) {
	err := describeScriptClass(d, command)
	return command.Description, err
}

// describeScriptClass gives a script command that runs a command class the class's own description, help,
// usage and definition, as Composer's doRun adds the class itself as the script's command.
func describeScriptClass(d *script.Dispatcher, command *Command) error {
	if command.scriptClass == "" || command.classDescribed {
		return nil
	}
	described, err := d.CommandClass(command.Name, command.scriptClass, command.Description)
	if err != nil || described == nil {
		return err
	}
	command.classDescribed = true
	command.Description, command.Aliases, command.Hidden = described.Description, described.Aliases, described.Hidden
	command.Help, command.Usages, command.Definition = described.Help, described.Usages, pluginDefinition(*described)
	return nil
}

// describeScriptClasses describes the script commands that run a command class, for list and help. A project
// that fails to load, as getComposer(false) swallows it, or no PHP loads no class, so the commands keep the
// descriptions composer.json gives them.
func (c *Context) describeScriptClasses(commands ...*Command) error {
	var d *script.Dispatcher
	for _, command := range commands {
		if command.scriptClass == "" || command.classDescribed {
			continue
		}
		if d == nil {
			p := c.project
			if p == nil {
				var err error
				if p, err = c.loadProject(c.Command.Name, false, nil); err != nil {
					return nil //nolint:nilerr // Composer lists the scripts of a project it cannot load.
				}
				c.project = p
			}
			var err error
			if d, err = p.Scripts(); err != nil || d.PHP == "" {
				return nil //nolint:nilerr // As above: the descriptions composer.json gives stay.
			}
		}
		if err := describeScriptClass(d, command); err != nil {
			return err
		}
	}
	return nil
}

func (c *Context) listScripts() error {
	rows, err := c.scriptRows()
	if err != nil || len(rows) == 0 {
		return err
	}
	if drawsReports(c.IO) {
		return c.drawScripts(rows)
	}
	c.IO.WriteError("<info>scripts:</info>")
	table := make([][]string, len(rows))
	for i, row := range rows {
		table[i] = []string{"  " + ui.Escape(row[0]), ui.Escape(row[1])}
	}
	for _, line := range ui.CompactTable(table) {
		c.IO.Write(line)
	}
	return nil
}

// drawScripts draws run-script --list on a color terminal: the scripts, then the event hooks with how
// many commands each runs.
func (c *Context) drawScripts(rows [][2]string) error {
	p, err := c.scriptProject()
	if err != nil {
		return err
	}
	scripts := p.Root.Data().Scripts
	var named, hooks []reportRow
	first := ""
	for _, row := range rows {
		commands := scriptCommands(phpjson.Path(scripts, row[0]))
		if isScriptEvent(row[0]) || slices.Contains(hookNames, row[0]) {
			hooks = append(hooks, reportRow{cells: []string{"<pico-name>" + ui.Escape(row[0]) + "</pico-name>", badge("pico-muted", ui.Count(len(commands), "command"))}})
			continue
		}
		// A described script wraps its description; one without shows its commands, cut to fit.
		description, wrap := ui.Escape(row[1]), true
		if row[1] == "" || row[1] == defaultScriptDescription(row[0]) {
			description, wrap = badge("pico-muted", strings.Join(commands, ", ")), false
		}
		if first == "" {
			first = ui.Escape(row[0])
		}
		named = append(named, reportRow{cells: []string{"<pico-name>" + ui.Escape(row[0]) + "</pico-name>", description}, wrap: wrap})
	}
	view := startReport(c, "run-script", ui.ManifestName()+" · "+ui.Count(len(named), "script"))
	if len(named) > 0 {
		view.section("Scripts", named)
	}
	if len(hooks) > 0 {
		view.section("Event hooks", hooks)
	}
	view.addSummary(ui.Count(len(named), "script"), ui.Count(len(hooks), "event hook"))
	if first != "" {
		view.card(ui.Card{Tone: ui.ToneNote, Title: "Run a script", Try: []string{"pico run-script " + first, "pico " + first}})
	}
	view.flush()
	return nil
}

// scriptCommands are the commands a script entry runs: one string or a list of them.
func scriptCommands(value any) []string {
	list, ok := value.(*phpjson.Array)
	if !ok {
		return []string{phpjson.ToString(value)}
	}
	commands := make([]string, 0, list.Len())
	for _, key := range list.Keys() {
		command, _ := list.Get(key)
		commands = append(commands, phpjson.ToString(command))
	}
	return commands
}

// defaultScriptDescription is the description a script command gets when scripts-descriptions has none.
func defaultScriptDescription(name string) string {
	return "Runs the " + name + " script as defined in composer.json"
}

// selectScript asks which script to run, as RunScriptCommand::interact does with a ChoiceQuestion.
func (c *Context) selectScript() error {
	rows, err := c.scriptRows()
	if err != nil || len(rows) == 0 {
		return err
	}
	width := 0
	for _, row := range rows {
		width = max(width, len(row[0]))
	}
	lead := []string{"Script to run: "}
	choices := make([]ui.Choice, 0, len(rows))
	for _, row := range rows {
		lead = append(lead, fmt.Sprintf("  [<info>%-*s</info>] %s", width, row[0], row[1]))
		choices = append(choices, ui.Choice{Key: row[0], Label: ui.Escape(row[0]), Note: ui.Escape(row[1])})
	}
	answer, err := c.IO.Choose(c.Ctx, ui.Question{Lead: strings.Join(lead, "\n"), Composer: " > ", Title: "Which script should run?", Choices: choices}, "")
	if err != nil {
		return err
	}
	chosen, err := chooseScript(rows, strings.TrimSpace(answer))
	if err != nil {
		return err
	}
	c.Input.arguments["script"] = chosen
	return nil
}

// chooseScript is ChoiceQuestion's validator for named choices: a description picks its script, and so
// does a name.
func chooseScript(rows [][2]string, answer string) (string, error) {
	var matches []string
	for _, row := range rows {
		if row[1] == answer {
			matches = append(matches, row[0])
		}
	}
	if len(matches) > 1 {
		return "", consoleErrorf(`The provided answer is ambiguous. Value should be one of "%s".`, strings.Join(matches, `" or "`)).
			titled("Several scripts match "+ui.Escape(answer), "Type the script's name.")
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	for _, row := range rows {
		if row[0] == answer {
			return answer, nil
		}
	}
	return "", consoleErrorf(`Invalid script name "%s"`, answer).titled("No script named "+ui.Escape(answer), "Type one of the names in brackets.")
}

// scriptAliasDefinition is ScriptAliasCommand's definition.
var scriptAliasDefinition = Definition{
	Arguments: []Argument{{Name: "args", Array: true, Default: []string{}}},
	Options: []Option{
		{Name: "dev", Description: "Sets the dev mode.", Default: false},
		{Name: "no-dev", Description: "Disables the dev mode.", Default: false},
	},
}

// scriptAliasCommand is ScriptAliasCommand: a script that is not an event, run by its own name.
func scriptAliasCommand(name, description, class string, aliases []string) *Command {
	return &Command{
		Name: name, Aliases: aliases, Description: description, ignoreValidation: true, scriptClass: class,
		Help:       "The <info>run-script</info> command runs scripts defined in composer.json:\n\n<info>php composer.phar run-script post-update-cmd</info>\n\nRead more at https://getcomposer.org/doc/03-cli.md#run-script--run",
		Definition: scriptAliasDefinition,
		Run: func(c *Context) error {
			c.IO.Wording = PicoWording
			p, err := c.scriptProject()
			if err != nil {
				return err
			}
			d, err := p.Scripts()
			if err != nil {
				return err
			}
			described, err := d.CommandClass(name, class, description)
			if err != nil {
				return err
			}
			if described == nil {
				class = ""
			}
			devMode := c.Input.OptionBool("dev") || !c.Input.OptionBool("no-dev")
			d.Env.Set("COMPOSER_DEV_MODE", script.DevModeValue(devMode))
			aliasInput := firstToken.ReplaceAllString(c.Input.String(), "")
			return c.runDrawn(name, func() (int, error) {
				return d.Dispatch(&script.Event{
					Name: name, DevMode: devMode, Args: inputList(c.Input.Argument("args")), AliasInput: &aliasInput, CommandClass: class,
				})
			})
		},
	}
}

var firstToken = lazyregexp.New(`^\S+ ?`)

// registerScripts adds the root package's scripts that are not events as commands, as Composer's doRun
// does before it finds the command.
func (a *App) registerScripts(out *ui.IO, manifest scriptManifest) error {
	scripts := manifest.scripts()
	if scripts == nil {
		return nil
	}
	for _, key := range scripts.Keys() {
		name := key.String()
		if isScriptEvent(name) {
			continue
		}
		if _, taken := a.registry.byName[name]; taken {
			out.Notify(ui.Normal, ui.Warning("<warning>A script named "+name+" would override a Composer command and has been skipped</warning>",
				"Script "+ui.Escape(name)+" skipped", "Pico already has a command with that name. Run it with <pico-name>pico run-script "+ui.Escape(name)+"</pico-name>."))
			continue
		}
		description := defaultScriptDescription(name)
		if value, ok := manifest.description(name); ok {
			description = value
		}
		aliases, err := manifest.aliases(name)
		if err != nil {
			return err
		}
		class, _ := phpjson.Path(manifest.root, "scripts", name).(string)
		if !script.IsClassName(class) {
			class = ""
		}
		a.registry.add(scriptAliasCommand(name, description, class, aliases))
	}
	return nil
}

var errScriptAliases = errors.New(`"scripts-aliases" element array values should contain only strings`)

// scriptManifest is composer.json as Composer's doRun reads it to add script commands: decoded, not loaded.
type scriptManifest struct{ root *phpjson.Array }

// readScriptManifest reads the project's manifest, the JSON a pico.yaml generates included. A manifest
// that is missing or invalid adds no commands.
func readScriptManifest(env *Env) scriptManifest {
	files := manifestname.Select(composerValue(env), func(path string) bool {
		_, err := env.Stat(path)
		return err == nil
	})
	cwd := getwd(env)
	var data []byte
	if files.YAML != "" {
		yaml, err := os.ReadFile(inDirectory(cwd, files.YAML))
		if err != nil {
			return scriptManifest{}
		}
		if data, err = manifest.ToJSON(yaml); err != nil {
			return scriptManifest{}
		}
	} else {
		var err error
		if data, err = os.ReadFile(inDirectory(cwd, files.JSON)); err != nil {
			return scriptManifest{}
		}
	}
	decoded, err := phpjson.Decode(data, true)
	if err != nil {
		return scriptManifest{}
	}
	root, _ := decoded.(*phpjson.Array)
	return scriptManifest{root: root}
}

func (m scriptManifest) scripts() *phpjson.Array {
	scripts, _ := phpjson.Path(m.root, "scripts").(*phpjson.Array)
	return scripts
}

func (m scriptManifest) description(name string) (string, bool) {
	value := phpjson.Path(m.root, "scripts-descriptions", name)
	if value == nil {
		return "", false
	}
	return phpjson.ToString(value), true
}

func (m scriptManifest) aliases(name string) ([]string, error) {
	value := phpjson.Path(m.root, "scripts-aliases", name)
	if value == nil {
		return nil, nil
	}
	list, ok := value.(*phpjson.Array)
	if !ok {
		return nil, errScriptAliases
	}
	aliases := make([]string, 0, list.Len())
	for _, key := range list.Keys() {
		alias, _ := list.Get(key)
		text, ok := alias.(string)
		if !ok {
			return nil, errScriptAliases
		}
		aliases = append(aliases, text)
	}
	return aliases, nil
}
