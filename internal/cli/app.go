package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/banner"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/php"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/release"
	"github.com/WendellAdriel/pico/internal/script"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Env is everything Run takes from the process, so tests can run the whole command line in memory.
type Env struct {
	Args []string
	// Executable is Pico's full path, for help text that shows how to run it.
	Executable string
	Stdin      io.Reader
	Stdout     io.Writer
	Stderr     io.Writer
	// StdinTerminal, StdoutTerminal, and StderrTerminal report which streams are terminals.
	StdinTerminal  bool
	StdoutTerminal bool
	StderrTerminal bool
	// Width is the terminal width in columns, from COLUMNS or the terminal. Zero means unknown.
	Width  int
	Getenv func(string) (string, bool)
	// Environ lists the environment as KEY=value pairs. Nil means os.Environ.
	Environ func() []string
	Setenv  func(key, value string) error
	// Unsetenv removes a variable. Nil means os.Unsetenv when Setenv is nil too, and otherwise setting it empty.
	Unsetenv func(key string) error
	Chdir    func(dir string) error
	Getwd    func() (string, error)
	Stat     func(name string) (os.FileInfo, error)
	// DetachNotifications sends notify-on-install's POSTs from a separate Pico process started from
	// Executable, so installs end without waiting for the server.
	DetachNotifications bool
}

// Context is what a running command gets.
type Context struct {
	Ctx     context.Context
	IO      *ui.IO
	Input   *Input
	App     *App
	Command *Command
	Env     *Env
	// project is the project a script command loaded, and loaded every project the command loaded, whose
	// PHP hosts stop when it ends.
	project *project.Project
	loaded  []*project.Project
	// host is the bridge host the command's projects share, and initialized records that
	// pre-command-run ran.
	host        *script.Host
	initialized bool
	// pluginProject is the last project whose plugins were loaded.
	pluginProject *project.Project
	// preloadedProject is set when project came from the load for plugin commands, which leaves the
	// pre-command-run event to the command.
	preloadedProject bool
	// probes wait for the platform probes the command started.
	probes []func()
	// initLoaded records that the project BaseCommand::initialize loads once per command has loaded: the
	// local one, or the global one when there is none.
	initLoaded bool
}

// platformProbe starts probing the PHP on the PATH for the command. The command's end waits for it, so
// a command that stops early leaves no probe writing its cache.
func (c *Context) platformProbe() func() (*platform.Facts, error) {
	facts := project.StartPlatformProbe(c.Ctx, environOf(c.Env), c.Env.Getenv)
	c.probes = append(c.probes, func() { _, _ = facts() })
	return facts
}

// App is Pico's command line application: Composer's commands and global options.
type App struct {
	// sudoCleared closes once sudo's cached credentials are dropped (rootChecks).
	sudoCleared chan struct{}
	name        string
	version     string
	date        string
	global      Definition
	registry    *registry
	self        string
	path        string
	width       int

	// NoPlugins and NoScripts record --no-plugins and --no-scripts for the commands that load them.
	NoPlugins bool
	// preloaded holds the project loaded for plugin commands, which the command that runs takes over.
	preloaded *Context
	NoScripts bool
	// phpExitCode is the exit code of a plugin host that failed, which replaces the command's, or 0.
	phpExitCode int
	// initialDir is where the run started, or --working-dir: exec runs binaries there, even under global.
	initialDir string
	// reportName is the command a report's header names when another command runs it, as outdated runs show.
	reportName string
}

// ExitError ends a command with a specific exit code after its output is written.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string {
	if e.Err == nil {
		return "exit status " + strconv.Itoa(e.Code)
	}
	return e.Err.Error()
}

func (e *ExitError) Unwrap() error {
	return e.Err
}

// New builds the application with every Composer 2.11.4 command. version has no "v" prefix.
func New(version, date string) *App {
	commands := make([]*Command, 0, len(composerCommands)+len(picoCommands))
	for i := range composerCommands {
		command := withPicoOptions(composerCommands[i])
		commands = append(commands, &command)
	}
	for i := range picoCommands {
		commands = append(commands, &picoCommands[i])
	}
	app := &App{name: "Pico", version: version, date: date, global: withPicoWording(Command{Definition: composerGlobal}).Definition}
	app.registry = newRegistry(commands)
	app.registry.byName["help"].Run = runHelp
	app.registry.byName["list"].Run = runList
	app.registry.byName["config"].Run = initialized(runConfig)
	app.registry.byName["init"].Run = initialized(runInit)
	app.registry.byName["install"].Run = drawn("install", runInstall)
	app.registry.byName["update"].Run = drawn("update", runUpdate)
	app.registry.byName["remove"].Run = drawn("remove", runRemove)
	app.registry.byName["require"].Run = drawn("require", runRequire)
	app.registry.byName["dump-autoload"].Run = runDumpAutoload
	app.registry.byName["reinstall"].Run = drawn("reinstall", runReinstall)
	app.registry.byName["validate"].Run = runValidate
	app.registry.byName["check-platform-reqs"].Run = runCheckPlatformReqs
	app.registry.byName["about"].Run = runAbout
	app.registry.byName["diagnose"].Run = runDiagnose
	app.registry.byName["completion"].Run = runCompletion
	app.registry.byName["_complete"].Run = runComplete
	app.registry.byName["show"].Run = runShow
	app.registry.byName["status"].Run = runStatus
	app.registry.byName["browse"].Run = runBrowse
	app.registry.byName["search"].Run = runSearch
	app.registry.byName["suggests"].Run = runSuggests
	app.registry.byName["fund"].Run = runFund
	app.registry.byName["licenses"].Run = runLicenses
	app.registry.byName["depends"].Run = runDepends
	app.registry.byName["prohibits"].Run = runProhibits
	app.registry.byName["outdated"].Run = runOutdated
	app.registry.byName["run-script"].Run = runRunScript
	app.registry.byName["audit"].Run = runAudit
	app.registry.byName["policy"].Run = initialized(runPolicy)
	app.registry.byName["clear-cache"].Run = runClearCache
	app.registry.byName["repository"].Run = initialized(runRepository)
	app.registry.byName["bump"].Run = runBump
	app.registry.byName["global"].Run = runGlobal
	app.registry.byName["exec"].Run = runExec
	app.registry.byName["archive"].Run = runArchive
	app.registry.byName["create-project"].Run = runCreateProject
	app.registry.byName["self-update"].Run = runSelfUpdate
	// GlobalCommand checks its own arguments, after the application has created its home.
	app.registry.byName["global"].ignoreValidation = true
	return app
}

// waitSudoCleared waits for rootChecks' clearing of sudo credentials, which must finish before anything
// Pico starts could use sudo, and before Pico exits.
func (a *App) waitSudoCleared() {
	if a.sudoCleared != nil {
		<-a.sudoCleared
	}
}

func (a *App) displayVersion() string {
	return a.version
}

func (a *App) longVersion() string {
	return strings.TrimSpace(fmt.Sprintf("<info>%s</info> version <comment>%s</comment> %s", a.name, a.version, a.date))
}

// versionCard is a framed box holding the version, build date, and the Composer release Pico targets.
// Under the banner it leaves the tagline to the banner.
func (a *App) versionCard(decorated, underBanner bool) string {
	rows := [][2]string{{"Version", a.version}}
	if a.date != "" {
		rows = append(rows, [2]string{"Built", a.date})
	}
	rows = append(rows, [2]string{"Targets", "Composer " + release.ComposerVersion})
	var lines []string
	for _, r := range rows {
		lines = append(lines, ui.Format(fmt.Sprintf("<pico-muted>%-9s</pico-muted> <pico-name>%s</pico-name>", r[0], ui.Escape(r[1])), decorated))
	}
	var b strings.Builder
	b.WriteString("\n")
	if !underBanner {
		// A terminal too narrow for the banner may be too narrow for the tagline too, so it wraps to fit.
		fit := a.width - len(ui.Indent) - 5
		lines = append(lines, "")
		for _, line := range ui.WrapRendered(banner.Tagline, fit) {
			lines = append(lines, ui.Format("<pico-muted>"+line+"</pico-muted>", decorated))
		}
	}
	width := 0
	for _, line := range lines {
		width = max(width, ansi.StringWidth(line)+4)
	}
	b.WriteString(ui.Panel(a.name, lines, width, false, decorated) + "\n")
	b.WriteString("\n")
	return b.String()
}

// Run runs one command line and returns the exit code, following Composer's Application::run and doRun.
func (a *App) Run(ctx context.Context, env *Env) int {
	defer a.waitSudoCleared()
	if env.Getenv == nil {
		env.Getenv = os.LookupEnv
	}
	if env.Unsetenv == nil {
		if env.Setenv == nil {
			env.Unsetenv = os.Unsetenv
		} else {
			setenv := env.Setenv
			env.Unsetenv = func(key string) error { return setenv(key, "") }
		}
	}
	if env.Setenv == nil {
		env.Setenv = os.Setenv
	}
	if env.Chdir == nil {
		env.Chdir = os.Chdir
	}
	if env.Getwd == nil {
		env.Getwd = os.Getwd
	}
	if env.Stat == nil {
		env.Stat = os.Stat
	}
	a.self = "pico"
	if len(env.Args) > 0 {
		a.self = env.Args[0]
	}
	a.path = env.Executable
	if a.path == "" {
		a.path = a.self
	}
	a.width = env.Width
	if columns, ok := env.Getenv("COLUMNS"); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(columns)); err == nil {
			a.width = n
		}
	}
	if a.width <= 0 {
		a.width = 80
	}

	input := &Input{tokens: slices.Clone(env.Args[min(1, len(env.Args)):])}
	out := &ui.IO{
		In:           env.Stdin,
		Out:          env.Stdout,
		Err:          env.Stderr,
		OutDecorated: ui.ColorSupported(env.StdoutTerminal, env.Getenv),
		ErrDecorated: ui.ColorSupported(env.StderrTerminal, env.Getenv),
		Verbosity:    ui.Normal,
		Interactive:  true,
		Terminal:     env.StdinTerminal && env.StderrTerminal,
		ErrTerminal:  env.StderrTerminal,
		Width:        a.width,
	}
	a.configureIO(input, out, env)
	if a.reportsStatus(out, env) {
		defer a.restoreTerminalStatus(env)()
	}

	var running *Command
	code, err := a.runComposer(ctx, input, out, env, &running)
	if a.preloaded != nil {
		// No command took over the project loaded for plugin commands.
		for _, p := range a.preloaded.loaded {
			_ = p.Close()
		}
	}
	if err == nil {
		return a.finished(ctx, out, code)
	}
	var exit *ExitError
	if errors.As(err, &exit) && exit.Err == nil {
		return a.finished(ctx, out, exit.Code)
	}
	// Ctrl-C in a prompt arrives as a key in raw mode, not as a signal, and ends Pico as SIGINT would.
	// A signal ends it quietly, as PHP's default handler ends Composer.
	if errors.Is(err, ui.ErrCanceled) || ctx.Err() != nil {
		a.phpExitCode = 0
		return a.finished(ctx, out, 130)
	}
	// Composer reports the error before the exception is rendered.
	a.finished(ctx, out, 1)
	a.renderError(out, err, running)
	if a.phpExitCode > 0 {
		return a.phpExitCode
	}
	if errors.As(err, &exit) && exit.Code > 0 {
		return min(exit.Code, 255)
	}
	// Composer exits with Installer::ERROR_TRANSPORT_EXCEPTION, since HTTP status codes do not fit an exit code.
	var failed *transport.TransportError
	if errors.As(err, &failed) {
		return 100
	}
	return 1
}

// reportsStatus starts reporting the program status to the terminal, as Composer's doRun does, except
// for shell completion.
func (a *App) reportsStatus(out *ui.IO, env *Env) bool {
	if len(env.Args) > 1 && env.Args[1] == "_complete" {
		return false
	}
	if !out.EnableProgramStatus(env.Getenv) {
		return false
	}
	out.StartProgramStatus()
	return true
}

// restoreTerminalStatus turns status reporting off for child processes while the command runs, so only
// this process reports, and returns the call that restores the variable.
func (a *App) restoreTerminalStatus(env *Env) func() {
	original, set := env.Getenv("COMPOSER_TERMINAL_STATUS")
	_ = env.Setenv("COMPOSER_TERMINAL_STATUS", "off")
	return func() {
		if set {
			_ = env.Setenv("COMPOSER_TERMINAL_STATUS", original)
		} else {
			_ = env.Unsetenv("COMPOSER_TERMINAL_STATUS")
		}
	}
}

// finished reports the exit code to the terminal and returns it, or the code of a plugin host that failed.
// A signal means the person canceled the command.
func (a *App) finished(ctx context.Context, out *ui.IO, code int) int {
	if a.phpExitCode > 0 && ctx.Err() == nil {
		code = a.phpExitCode
	}
	status := ui.StatusFromExitCode(code)
	if ctx.Err() != nil {
		status = ui.ProgramStatus{State: ui.StateIdle}
	}
	out.WriteProgramStatus(status)
	return code
}

// configureIO follows Symfony's Application::configureIO.
func (a *App) configureIO(input *Input, out *ui.IO, env *Env) {
	switch {
	case input.hasParameterOption([]string{"--ansi"}, true):
		out.OutDecorated, out.ErrDecorated = true, true
	case input.hasParameterOption([]string{"--no-ansi"}, true):
		out.OutDecorated, out.ErrDecorated = false, false
	}
	if input.hasParameterOption([]string{"--no-interaction", "-n"}, true) {
		out.Interactive = false
	}
	value, _ := env.Getenv("SHELL_VERBOSITY")
	shellVerbosity, _ := strconv.Atoi(strings.TrimSpace(value))
	switch shellVerbosity {
	case -1:
		out.Verbosity = ui.Quiet
	case 1:
		out.Verbosity = ui.Verbose
	case 2:
		out.Verbosity = ui.VeryVerbose
	case 3:
		out.Verbosity = ui.Debug
	default:
		shellVerbosity = 0
	}
	verbose := input.parameterOption([]string{"--verbose"}, false, true)
	switch {
	case input.hasParameterOption([]string{"--quiet", "-q"}, true):
		out.Verbosity, shellVerbosity = ui.Quiet, -1
	case input.hasParameterOption([]string{"-vvv"}, true) || input.hasParameterOption([]string{"--verbose=3"}, true):
		out.Verbosity, shellVerbosity = ui.Debug, 3
	case input.hasParameterOption([]string{"-vv"}, true) || input.hasParameterOption([]string{"--verbose=2"}, true):
		out.Verbosity, shellVerbosity = ui.VeryVerbose, 2
	case input.hasParameterOption([]string{"-v", "--verbose=1", "--verbose"}, true) || phpTruthy(verbose):
		out.Verbosity, shellVerbosity = ui.Verbose, 1
	}
	if shellVerbosity == -1 {
		out.Interactive = false
	}
	_ = env.Setenv("SHELL_VERBOSITY", strconv.Itoa(shellVerbosity))
}

func phpTruthy(value any) bool {
	switch v := value.(type) {
	case string:
		return v != "" && v != "0"
	case bool:
		return v
	}
	return false
}

// runComposer follows Composer's doRunComposer for the parts that do not need a project:
// interaction, the cache switch, the working directory, and --profile.
func (a *App) runComposer(ctx context.Context, input *Input, out *ui.IO, env *Env, running **Command) (int, error) {
	a.NoPlugins = input.hasParameterOption([]string{"--no-plugins"}, false)
	a.NoScripts = input.hasParameterOption([]string{"--no-scripts"}, false)
	testing, _ := env.Getenv("COMPOSER_TESTS_ARE_RUNNING")
	noInteraction, _ := env.Getenv("COMPOSER_NO_INTERACTION")
	if testing != "1" && (phpTruthy(noInteraction) || !env.StdinTerminal) {
		out.Interactive = false
	}
	if input.hasParameterOption([]string{"--no-cache"}, false) {
		out.WriteErrorAt(ui.Debug, "Disabling cache usage")
		_ = env.Setenv("COMPOSER_CACHE_DIR", "/dev/null")
	}
	if a.initialDir == "" {
		a.initialDir = getwd(env)
	}
	dir, workingDir := input.parameterOption([]string{"--working-dir", "-d"}, nil, true).(string)
	if workingDir {
		if info, err := env.Stat(dir); err != nil || !info.IsDir() {
			return 1, consoleErrorf("Invalid working directory specified, %s does not exist.", dir).
				titled("Working directory not found", ui.Escape(dir+" does not exist."))
		}
		if err := env.Chdir(dir); err != nil {
			return 1, err
		}
		cwd, _ := env.Getwd()
		a.initialDir = cwd
		if cwd == "" {
			cwd = dir
		}
		out.WriteErrorAt(ui.Debug, "Changed CWD to "+cwd)
	}

	command, found := a.commandNameBeforeBinding(input)
	// The header comes first on a color terminal, so warnings from loading the project wait for it.
	out.HoldWarnings()
	defer out.ReleaseWarnings()
	a.syncGlobalConfig(out, env, false)
	defer a.syncGlobalConfig(out, env, true)
	tracked, err := syncManifest(ctx, env, command, found)
	if err != nil {
		return 1, err
	}
	if !workingDir {
		previous, err := a.useParentProject(ctx, input, out, env, command, found)
		if err != nil {
			return 1, err
		}
		if previous != "" {
			defer func() { _ = env.Chdir(previous) }()
		}
		// A command run from a subdirectory finds the parent's pico.yaml only now.
		if previous != "" && tracked == nil {
			if tracked, err = syncManifest(ctx, env, command, found); err != nil {
				return 1, err
			}
		}
	}
	ui.SetProjectFiles(projectFiles(env))
	if err := a.usePHPChoice(ctx, input, out, env, command, found); err != nil {
		return 1, err
	}
	proceed, err := a.rootChecks(ctx, input, out, env, command, found)
	if err != nil || !proceed {
		return 1, err
	}
	if err := a.addPluginCommands(ctx, input, out, env, command, found); err != nil {
		return 1, err
	}
	if err := a.addScriptCommands(input, out, env, command, found); err != nil {
		return 1, err
	}
	// A script command exists only now, and reads the manifest like the built-in commands.
	if !found {
		if command, found = a.commandNameBeforeBinding(input); !found {
			out.DropHeader()
		}
		if found && tracked == nil {
			if tracked, err = syncManifest(ctx, env, command, found); err != nil {
				return 1, err
			}
		}
	}

	started := time.Now()
	if input.hasParameterOption([]string{"--profile"}, false) {
		out.ProfileStart = started
	}
	code, err := a.doRun(ctx, input, out, env, running)
	if tracked != nil {
		// A failed command may still have changed composer.json, so a failed merge is reported either way.
		if finishErr := tracked.Finish(); finishErr != nil {
			if err == nil {
				code = 1
			}
			err = errors.Join(err, finishErr)
		}
		err = explainYAML(err, tracked)
	}
	if err != nil {
		a.githubError(out, env, err)
		return code, err
	}
	if input.hasParameterOption([]string{"--profile"}, false) {
		var memory runtime.MemStats
		runtime.ReadMemStats(&memory)
		out.WriteError(fmt.Sprintf("<info>Memory usage: %sMiB (peak: %sMiB), time: %ss</info>",
			phpRound(float64(memory.HeapAlloc)/1024/1024), phpRound(float64(memory.Sys)/1024/1024), phpRound(time.Since(started).Seconds())))
	}
	return code, nil
}

// phpRound prints a number as PHP prints round($value, 2).
func phpRound(value float64) string {
	return strconv.FormatFloat(math.Round(value*100)/100, 'f', -1, 64)
}

// githubError writes a workflow command so GitHub Actions shows the error, as Composer's GithubActionError does.
func (a *App) githubError(out *ui.IO, env *Env, err error) {
	var annotated annotatedError
	if !githubActions(env) || errors.Is(err, ui.ErrCanceled) || errors.As(err, &annotated) {
		return
	}
	out.Write("::error ::" + escapeData(err.Error()))
}

func githubActions(env *Env) bool {
	actions, _ := env.Getenv("GITHUB_ACTIONS")
	testing, _ := env.Getenv("COMPOSER_TESTS_ARE_RUNNING")
	return phpTruthy(actions) && !phpTruthy(testing)
}

// escapeData and escapeProperty escape workflow command text as GithubActionError does.
func escapeData(data string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(data)
}

func escapeProperty(property string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A", ":", "%3A", ",", "%2C").Replace(property)
}

// doRun follows Symfony's Application::doRun.
func (a *App) doRun(ctx context.Context, input *Input, out *ui.IO, env *Env, running **Command) (int, error) {
	if input.hasParameterOption([]string{"--version", "-V"}, true) {
		// Scripts read one plain line; a person at a color terminal gets the banner, still, and a version box.
		if out.OutDecorated && !out.ASCII {
			shown := drawBanner(ctx, out, env, a.width, a.version, false)
			out.WriteRaw(a.versionCard(out.OutDecorated, shown))
		} else {
			out.Write(a.longVersion())
		}
		return 0, nil
	}
	_ = input.bind(a.global)
	name := input.firstArgument()
	var helpTarget *Command
	wantHelp := input.hasParameterOption([]string{"--help", "-h"}, true)
	if wantHelp && name == "" {
		// Symfony shows help for the default command with fresh input.
		name = "help"
		input = &Input{tokens: []string{"help", "list"}}
	}
	defaultCommand := name == ""
	if defaultCommand {
		name = "list"
	}

	command, err := a.registry.find(name, a.width)
	if err != nil {
		var notFound *CommandNotFoundError
		if !errors.As(err, &notFound) || len(notFound.Alternatives) != 1 || !out.Interactive || notFound.Namespace {
			return 1, err
		}
		alternative := notFound.Alternatives[0]
		out.Write("")
		if out.OutDecorated {
			out.WriteRaw(ui.Card{Tone: ui.ToneError, Title: "Pico has no " + ui.Escape(name) + " command"}.Render(a.width, out.ASCII, true) + "\n")
		} else {
			out.Write(indentLines(ui.Box("Error", []string{fmt.Sprintf(`Command "%s" is not defined.`, name)}, a.width-2, out.ASCII), " "))
		}
		out.Write("")
		run, confirmErr := out.Confirm(ctx, ui.Question{
			Composer: fmt.Sprintf(` <pico-accent>?</pico-accent> Run <pico-name>%s</pico-name> instead? <pico-muted>(y/N)</pico-muted> `, ui.Escape(alternative)),
			Title:    "Run <pico-name>" + ui.Escape(alternative) + "</pico-name> instead?",
		}, false)
		if confirmErr != nil {
			return 1, confirmErr
		}
		if !run {
			return 1, nil
		}
		command, err = a.registry.find(alternative, a.width)
		if err != nil {
			return 1, err
		}
	}
	if wantHelp && name != "help" {
		helpTarget = command
		command = a.registry.byName["help"]
	}
	*running = command
	return a.runCommand(ctx, command, helpTarget, defaultCommand, input, out, env)
}

// runCommand follows Symfony's Command::run: bind to the merged definition, validate, then execute.
// Without a command name, the command argument becomes optional, as Symfony does for its default command.
func (a *App) runCommand(ctx context.Context, command, helpTarget *Command, defaultCommand bool, input *Input, out *ui.IO, env *Env) (int, error) {
	global := slices.Clone(a.global.Arguments)
	if defaultCommand {
		for i := range global {
			if global[i].Name == "command" {
				global[i].Required, global[i].Default = false, command.Name
			}
		}
	}
	definition := Definition{
		Arguments: append(global, command.Definition.Arguments...),
		Options:   command.Definition.withOptions(a.global.Options).Options,
	}
	if err := input.bind(definition); err != nil && command.Name != "help" && !command.ignoreValidation {
		return 1, err
	}
	if err := input.validate(); err != nil && !command.ignoreValidation {
		return 1, err
	}
	c := &Context{Ctx: ctx, IO: out, Input: input, App: a, Command: command, Env: env}
	if pre := a.preloaded; pre != nil {
		a.preloaded = nil
		c.host, c.loaded, c.project, c.pluginProject, c.preloadedProject = pre.host, pre.loaded, pre.pluginProject, pre.pluginProject, true
		if c.host != nil {
			c.host.NestedInstall = c.nestedInstall
		}
	}
	if helpTarget != nil {
		c.Command = helpTarget
	}
	err := c.initializeOutsideProject()
	if err == nil {
		err = command.Run(c)
	}
	for _, p := range c.loaded {
		_ = p.Close()
	}
	for _, wait := range c.probes {
		wait()
	}
	if err != nil {
		return a.scriptFailure(out, env, err)
	}
	return 0, nil
}

// scriptFailure is how Composer's doRun ends on a script failure: a failed command's code without the
// error shown again, and the code a callback's or plugin's exception carries.
func (a *App) scriptFailure(out *ui.IO, env *Env, err error) (int, error) {
	var failed *script.ExecutionError
	if errors.As(err, &failed) {
		if a.NoPlugins && isRoot() && !out.Interactive && !fsutil.IsDocker() {
			if allowed, _ := env.Getenv("COMPOSER_ALLOW_SUPERUSER"); !phpTruthy(allowed) {
				out.Notify(ui.Quiet, ui.Failure("<error>Plugins have been disabled automatically as you are running as root, this may be the cause of the script failure.</error>\n<error>See also https://getcomposer.org/root</error>",
					"Plugins were off for this root run", "That may be why the script failed. See https://getcomposer.org/root."))
			}
		}
		return failed.Code, &ExitError{Code: failed.Code}
	}
	var thrown *php.RemoteError
	if errors.As(err, &thrown) {
		return thrown.ExitCode(), &ExitError{Code: thrown.ExitCode(), Err: err}
	}
	return 1, err
}

func runList(c *Context) error {
	if err := c.describeScriptClasses(c.App.registry.commands...); err != nil {
		return err
	}
	c.App.registry.wording()
	d := describer{app: c.App, io: c.IO, self: c.App.self}
	return d.describeApplication(describeOptions{
		format:    c.Input.OptionString("format"),
		raw:       c.Input.OptionBool("raw"),
		namespace: c.Input.ArgumentString("namespace"),
		short:     c.Input.OptionBool("short"),
	})
}

// runHelp describes the command given by --help, or the one named by its argument.
func runHelp(c *Context) error {
	command := c.Command
	if command.Name == "help" && !c.App.helpRequested(c.Input) {
		found, err := c.App.registry.find(c.Input.ArgumentString("command_name"), c.App.width)
		if err != nil {
			return err
		}
		command = found
	}
	if err := c.describeScriptClasses(command); err != nil {
		return err
	}
	c.App.registry.wording()
	d := describer{app: c.App, io: c.IO, self: c.App.self}
	return d.describeCommand(command, describeOptions{format: c.Input.OptionString("format"), raw: c.Input.OptionBool("raw")})
}

// helpRequested reports whether help runs for --help on the help command itself.
func (a *App) helpRequested(input *Input) bool {
	return input.hasParameterOption([]string{"--help", "-h"}, true) && input.firstArgument() == "help"
}

// renderError prints the error in a framed box on stderr, then the running command's usage.
func (a *App) renderError(out *ui.IO, err error, running *Command) {
	message := strings.TrimSpace(strings.ReplaceAll(err.Error(), "\r\n", "\n"))
	// The box wraps the text Pico prints, so the wording changes come first.
	if out.Wording != nil {
		message = out.Wording(message)
	}
	lines := []string{""}
	if message != "" {
		lines = strings.Split(message, "\n")
	}
	if out.DrawsCards() {
		a.renderErrorCard(out, err, lines, running)
		return
	}
	out.WriteErrorAt(ui.Quiet, "")
	out.WriteErrorAt(ui.Quiet, indentLines(ui.Box("Error", lines, a.width-2, out.ASCII), " "))
	if running != nil {
		out.WriteErrorAt(ui.Quiet, "")
		program := programName(a.self)
		usage := []string{program + " " + running.synopsis(true)}
		help := []string{fmt.Sprintf(`Run "%s help %s" for all options.`, program, running.Name)}
		if out.ErrDecorated {
			// The terminal would split a longer line mid-word. Plain output keeps Composer's lines whole.
			usage, help = ui.WrapRendered(usage[0], a.width-9), ui.WrapRendered(help[0], a.width-2)
		}
		out.WriteErrorAt(ui.Quiet, " <pico-muted>Usage:</pico-muted> "+ui.Escape(strings.Join(usage, "\n        ")))
		out.WriteErrorAt(ui.Quiet, " <pico-muted>"+ui.Escape(strings.Join(help, "\n "))+"</pico-muted>")
	}
	out.WriteErrorAt(ui.Quiet, "")
}

// renderErrorCard draws the error's card, or one with its message, and for a mistake in the command
// line points to the command's help.
func (a *App) renderErrorCard(out *ui.IO, err error, lines []string, running *Command) {
	card, ok := ui.CardOf(err)
	if !ok {
		card = ui.Card{Tone: ui.ToneError, Title: "Pico stopped"}
		for _, line := range lines {
			card.Body = append(card.Body, ui.Escape(line))
		}
	}
	var input *consoleError
	if running != nil && errors.As(err, &input) {
		program := programName(a.self)
		card.Try = append(card.Try, ui.Escape(program+" "+running.synopsis(true)), "<pico-name>"+ui.Escape(program+" help "+running.Name)+"</pico-name> <pico-muted>for all options</pico-muted>")
	}
	out.Notify(ui.Quiet, ui.Notice{Card: card})
}

func indentLines(text, margin string) string {
	return margin + strings.ReplaceAll(text, "\n", "\n"+margin)
}

// programName is the name people type to run Pico.
func programName(self string) string {
	name := strings.TrimSuffix(filepath.Base(self), ".exe")
	if name == "" || name == "." {
		return "pico"
	}
	return name
}
