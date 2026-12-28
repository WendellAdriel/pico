package script

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/binary"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/php"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Event is one dispatch of a script event, as Composer's ScriptEvent, PackageEvent or InstallerEvent.
type Event struct {
	Name    string
	DevMode bool
	// Args are the arguments the user passed, which Composer appends to each listener.
	Args []string
	// AliasInput is the script-alias-input flag: the command line after a script alias command's name.
	AliasInput *string
	// Optimize is the optimize flag of the autoload dump events.
	Optimize *bool
	// Originating is the event that referenced this script with @name.
	Originating *Event
	// Data describes a package or installer event for the PHP host, built only when a PHP listener runs;
	// nil for a script event.
	Data func() (*EventData, error)
	// Operation names a package event's operation for COMPOSER_DEBUG_EVENTS.
	Operation string
	// CommandClass is the command class a script command runs, whatever its name ends with.
	CommandClass string
	// OnEnd receives what plugin listeners left in the event object, such as a changed URL; nil when
	// the event's setters change nothing Go uses.
	OnEnd func(result json.RawMessage) error

	// id is the host's event object, shared by every PHP listener of the dispatch.
	id int
	// stopped is set when a PHP listener stopped the event; copies of the event share it.
	stopped *bool
}

// PoolAlias is an alias at place At in a pre-pool-create pool, over the package at place Of, or -1 when that
// package is not in the pool.
type PoolAlias struct {
	At            int    `json:"at"`
	Of            int    `json:"of"`
	Version       string `json:"version"`
	PrettyVersion string `json:"prettyVersion"`
	RootAlias     bool   `json:"rootAlias,omitempty"`
}

// EventData describes a PackageEvent or an InstallerEvent for the PHP host. Packages are JSON in
// ArrayDumper's format.
type EventData struct {
	Kind string `json:"kind"`
	// Operation is the package event's operation and Operations every operation of the run.
	Operation  json.RawMessage   `json:"operation,omitempty"`
	Operations []json.RawMessage `json:"operations,omitempty"`
	// Present and Result are the installer event's transaction ends.
	Present []json.RawMessage `json:"present,omitempty"`
	Result  []json.RawMessage `json:"result,omitempty"`
	// Local is the installed repository at the time of the event.
	Local []json.RawMessage `json:"local,omitempty"`
	// LocalNames is a script event's installed repository as package names in memory order. The host
	// reloads installed.json and keeps those packages in that order, so none of them crosses again. An
	// empty list empties the repository; nil leaves installed.json as it is.
	LocalNames        *[]string `json:"localNames,omitempty"`
	ExecuteOperations bool      `json:"executeOperations"`
	// Shared are a package or installer event's packages, which the host encodes into the fields above.
	Shared *EventPackages `json:"-"`

	// Command and Input are a command or pre-command-run event's command name and input.
	Command string `json:"command,omitempty"`
	Input   any    `json:"input,omitempty"`
	// Packages, Unacceptable and the rest are pre-pool-create's arguments. Packages is EncodePool's form.
	Packages     json.RawMessage   `json:"packages,omitempty"`
	Unacceptable []json.RawMessage `json:"unacceptable,omitempty"`
	// RootAt and RootAliasAt are the places in Packages of the root package and of its branch alias.
	RootAt      *int `json:"rootAt,omitempty"`
	RootAliasAt *int `json:"rootAliasAt,omitempty"`
	// Aliases are the other aliases in Packages and then Unacceptable, which the host builds over the
	// package they alias.
	Aliases        []PoolAlias       `json:"aliases,omitempty"`
	Requires       map[string]string `json:"requires,omitempty"`
	Stabilities    map[string]int    `json:"stabilities,omitempty"`
	StabilityFlags any               `json:"stabilityFlags,omitempty"`
	RootAliases    any               `json:"rootAliases,omitempty"`
	RootReferences any               `json:"rootReferences,omitempty"`
	// URL, Type and the context are a file download event's; Type is package or metadata.
	URL        string          `json:"url,omitempty"`
	Type       string          `json:"type,omitempty"`
	Package    json.RawMessage `json:"package,omitempty"`
	Repository string          `json:"repository,omitempty"`
	FileName   *string         `json:"fileName,omitempty"`
	Checksum   *string         `json:"checksum,omitempty"`
	// TransportOptions are a metadata download's options, and Response the metadata response.
	TransportOptions json.RawMessage `json:"transportOptions,omitempty"`
	Response         *EventResponse  `json:"response,omitempty"`
}

// EventResponse is the HTTP response post-file-download hands plugins for metadata.
type EventResponse struct {
	URL     string   `json:"url"`
	Status  int      `json:"status"`
	Headers []string `json:"headers"`
	Body    string   `json:"body"`
}

// PluginDispatcher runs the plugin listeners of a dispatch in the bridge host.
type PluginDispatcher interface {
	// Listening reports whether a plugin listens to the event.
	Listening(name string) bool
	// Begin creates the event object, or takes the one PHP dispatched, and lists its plugin listeners.
	Begin(d *Dispatcher, e *Event) (int, []PluginListener, error)
	// Call runs one listener and reports its exit code and whether it stopped the event.
	Call(d *Dispatcher, e *Event, id, index int) (int, bool, error)
	// End drops the event object and returns what its setters changed.
	End(d *Dispatcher, id int) (json.RawMessage, error)
}

// PHPRunner runs listeners that are PHP code, static Class::method callbacks and command classes, in the
// bridge host. It returns the listener's exit code.
type PHPRunner interface {
	Run(d *Dispatcher, e *Event, callable string) (int, error)
}

// ExecutionError is ScriptExecutionException: a listener failed with Code, which becomes the exit code.
type ExecutionError struct {
	Code   int
	Event  string
	Script string
}

func (e *ExecutionError) Error() string {
	return "Script " + e.Script + " handling the " + e.Event + " event returned with error code " + strconv.Itoa(e.Code)
}

// Unwrap is the exception PHP gets when the script failed while it waited on Pico.
func (e *ExecutionError) Unwrap() error {
	return &php.RemoteError{Class: scriptExecutionException, Message: e.Error(), Code: e.Code}
}

// Dispatcher is Composer's EventDispatcher for the root package's scripts.
type Dispatcher struct {
	Ctx context.Context
	IO  *ui.IO
	// Scripts are the root package's scripts by event, as RootPackage::getScripts returns them.
	Scripts *phpjson.Array
	// Binaries are the root package's bin entries, which a script may run by their name.
	Binaries []string
	// Autoload is the root package's autoload rules, which say whether a script's class without a namespace
	// could load.
	Autoload any
	// Dir is the working directory and BinDir the bin-dir setting, both absolute.
	Dir, BinDir string
	// HostDir is the bridge host's working directory when it is not Dir.
	HostDir string
	Env     *Environment
	// Pico is the running executable, which @composer and "composer ..." commands run.
	Pico string
	// PHP is the PHP binary for @php and PHP_BINARY, "" when there is none, and PHPIni its
	// allow_url_fopen, disable_functions and memory_limit values.
	PHP    string
	PHPIni func() (map[string]string, error)
	// Timeout is the process timeout in seconds, 0 for none. --timeout and
	// Composer\Config::disableProcessTimeout change it.
	Timeout int
	// Interactive and Terminal choose whether a child process gets the terminal, as executeTty does.
	Interactive, Terminal bool
	Stdin                 io.Reader
	Stdout, Stderr        io.Writer
	// RunScripts is false under --no-scripts: events have no script listeners then.
	RunScripts bool
	// PHPCode runs PHP callbacks; nil reports that Pico cannot run them.
	PHPCode PHPRunner
	// Plugins runs plugin listeners once plugins are loaded; nil before.
	Plugins PluginDispatcher
	// Composers gives the PHP host the projects it builds Composer objects from.
	Composers ComposerLoader
	// Retry is the command line that runs the command again without scripts, which a failure card shows.
	Retry string

	stack []string
	skip  []string
	// classmapClasses are the names the classmap's files declare, read once by mayAutoload.
	classmapClasses map[string]bool
}

// SkipFromEnvironment reads COMPOSER_SKIP_SCRIPTS, the events whose scripts do not run.
func (d *Dispatcher) SkipFromEnvironment() {
	d.skip = nil
	for _, name := range strings.Split(d.Env.Get("COMPOSER_SKIP_SCRIPTS"), ",") {
		if name = strings.TrimSpace(name); name != "" {
			d.skip = append(d.skip, name)
		}
	}
}

// HasListeners is hasEventListeners for a script event.
func (d *Dispatcher) HasListeners(name string) bool {
	return len(d.scriptListeners(name, true)) > 0 || d.pluginsListen(name)
}

// Listens reports whether a script or plugin listens to the event, without HasListeners' message about skipped ones.
func (d *Dispatcher) Listens(name string) bool {
	return len(d.scriptListeners(name, false)) > 0 || d.pluginsListen(name)
}

func (d *Dispatcher) pluginsListen(name string) bool {
	return d.Plugins != nil && d.Plugins.Listening(name)
}

func empty(value any) bool {
	if value == nil {
		return true
	}
	if list, ok := value.(*phpjson.Array); ok {
		return list.Len() == 0
	}
	return !phpjson.Truthy(value)
}

// scriptListeners is getScriptListeners. report prints that COMPOSER_SKIP_SCRIPTS skipped them.
func (d *Dispatcher) scriptListeners(name string, report bool) []string {
	if !d.RunScripts || d.Scripts == nil {
		return nil
	}
	value, _ := d.Scripts.GetString(name)
	if empty(value) {
		return nil
	}
	if slices.Contains(d.skip, name) {
		if report {
			d.IO.WriteErrorAt(ui.Verbose, "Skipped script listeners for <info>"+name+"</info> because of COMPOSER_SKIP_SCRIPTS")
		}
		return nil
	}
	list, ok := value.(*phpjson.Array)
	if !ok {
		return []string{phpjson.ToString(value)}
	}
	listeners := make([]string, 0, list.Len())
	for _, key := range list.Keys() {
		listener, _ := list.Get(key)
		listeners = append(listeners, phpjson.ToString(listener))
	}
	return listeners
}

// Dispatch is doDispatch: it runs every listener of the event, plugin listeners merged with the scripts
// as getListeners orders them, and returns the highest exit code. A failing command stops the dispatch
// with an ExecutionError, and a listener that stops propagation ends it.
func (d *Dispatcher) Dispatch(e *Event) (code int, err error) {
	if d.Env.Get("COMPOSER_DEBUG_EVENTS") != "" && phpjson.Truthy(d.Env.Get("COMPOSER_DEBUG_EVENTS")) {
		details := ""
		if e.Operation != "" {
			details = " (" + e.Operation + ")"
		}
		d.IO.WriteError("Dispatching <info>" + e.Name + "</info>" + details + " event")
	}
	scripts := d.scriptListeners(e.Name, true)
	if slices.Contains(d.stack, e.Name) {
		return 0, fmt.Errorf("Circular call to script handler '%s' detected", e.Name)
	}
	d.stack = append(d.stack, e.Name)
	defer func() { d.stack = d.stack[:len(d.stack)-1] }()

	var plugins []PluginListener
	if d.Plugins != nil && (e.id != 0 || d.Plugins.Listening(e.Name)) {
		if e.id, plugins, err = d.Plugins.Begin(d, e); err != nil {
			return 0, err
		}
		defer func() {
			result, endErr := d.Plugins.End(d, e.id)
			if err == nil && endErr == nil && e.OnEnd != nil {
				endErr = e.OnEnd(result)
			}
			if err == nil {
				err = endErr
			}
		}()
	}

	e.stopped = new(bool)
	highest := 0
	for _, listener := range mergeListeners(plugins, len(scripts)) {
		var code int
		var stopped bool
		if listener.plugin >= 0 {
			if label := plugins[listener.plugin].Label; label != nil {
				d.IO.WriteErrorAt(ui.Verbose, "> "+e.Name+argsSuffix(e.Args)+": "+*label)
			}
			code, stopped, err = d.Plugins.Call(d, e, e.id, listener.plugin)
		} else {
			if err = d.releasePHP(e, scripts[listener.script:]); err != nil {
				return 0, err
			}
			code, err = d.runListener(e, scripts[listener.script])
			stopped = *e.stopped
		}
		if err != nil {
			return 0, err
		}
		highest = max(highest, code)
		if stopped {
			break
		}
	}
	return highest, nil
}

// PHPReleaser is a PHPRunner that can stop its PHP process once no later listener of the command needs it.
type PHPReleaser interface {
	Release() error
}

// laterEvents are the script events a command can still dispatch after each one, whatever the command.
// Only after these does a command know which PHP listeners are left. The audit that ends an install or
// update downloads advisories, so the file download events follow every one of them.
var laterEvents = map[string][]string{
	"post-autoload-dump":      {"post-install-cmd", "post-update-cmd", "post-create-project-cmd", "pre-file-download", "post-file-download"},
	"post-install-cmd":        {"post-create-project-cmd", "pre-file-download", "post-file-download"},
	"post-update-cmd":         {"post-create-project-cmd", "pre-file-download", "post-file-download"},
	"post-create-project-cmd": {"pre-file-download", "post-file-download"},
}

// releasePHP stops the PHP host before the rest of a top-level event's scripts when none of them, and
// none of the events that can follow, runs PHP in it, so a script such as `php artisan` runs without
// the host idling beside it. Plugins keep the host, since their listeners hold its state.
func (d *Dispatcher) releasePHP(e *Event, rest []string) error {
	releaser, ok := d.PHPCode.(PHPReleaser)
	later, known := laterEvents[e.Name]
	if !ok || !known || len(d.stack) != 1 || d.Plugins != nil || d.needsPHP(rest, map[string]bool{}) {
		return nil
	}
	for _, name := range later {
		if d.needsPHP(d.scriptListeners(name, false), map[string]bool{}) {
			return nil
		}
	}
	return releaser.Release()
}

// needsPHP reports whether a listener runs PHP in the host, itself or through a script it references.
func (d *Dispatcher) needsPHP(listeners []string, seen map[string]bool) bool {
	for _, callable := range listeners {
		callable = noAdditionalArgs.ReplaceAllString(callable, "")
		switch {
		case strings.HasPrefix(callable, "@composer "):
		case isScriptReference(callable):
			name := ""
			if script := splitScriptArgs(callable[1:]); len(script) > 0 {
				name = script[0]
			}
			if !seen[name] {
				seen[name] = true
				if d.needsPHP(d.scriptListeners(name, false), seen) {
					return true
				}
			}
		case runsInHost(callable):
			return true
		}
	}
	return false
}

// ExecEvent is the event ExecCommand dispatches with the binary as its only listener.
const ExecEvent = "__exec_command"

// Exec is ExecCommand's dispatch: the binary runs as the one listener of ExecEvent, with the user's
// arguments, and prints no "> command" line.
func (d *Dispatcher) Exec(binary string, args []string) (int, error) {
	if d.Env.Get("COMPOSER_DEBUG_EVENTS") != "" && phpjson.Truthy(d.Env.Get("COMPOSER_DEBUG_EVENTS")) {
		d.IO.WriteError("Dispatching <info>" + ExecEvent + "</info> event")
	}
	return d.runListener(&Event{Name: ExecEvent, DevMode: true, Args: args, stopped: new(bool)}, binary)
}

// listener is a plugin listener's index, or -1 and a script's index.
type listener struct{ plugin, script int }

// mergeListeners orders plugin listeners, already by priority, with the scripts, which run at priority 0
// after the plugin listeners of that priority.
func mergeListeners(plugins []PluginListener, scripts int) []listener {
	merged := make([]listener, 0, len(plugins)+scripts)
	i := 0
	for ; i < len(plugins) && plugins[i].Priority >= 0; i++ {
		merged = append(merged, listener{plugin: i})
	}
	for s := range scripts {
		merged = append(merged, listener{plugin: -1, script: s})
	}
	for ; i < len(plugins); i++ {
		merged = append(merged, listener{plugin: i})
	}
	return merged
}

func argsSuffix(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return " (" + strings.Join(args, ", ") + ")"
}

func (d *Dispatcher) runListener(e *Event, callable string) (int, error) {
	if err := d.ensureBinDirIsInPath(); err != nil {
		return 0, err
	}
	args := e.Args
	if strings.Contains(callable, "@no_additional_args") {
		callable = noAdditionalArgs.ReplaceAllString(callable, "")
		args = nil
	}
	withArgs := e.Name
	if len(args) > 0 {
		withArgs += " (" + strings.Join(args, ", ") + ")"
	}
	switch {
	case isScriptReference(callable):
		verbose := "> " + withArgs + ": " + callable
		if strings.HasPrefix(callable, "@composer ") {
			// Composer names @composer calls only with -v; a drawn command shows each as a step.
			text := ""
			if d.IO.Verbosity >= ui.Verbose {
				text = verbose
			}
			d.IO.Emit(ui.Event{Kind: ui.EventScript, Text: text, ScriptEvent: e.Name, Script: callable})
			exec := d.withArgs(strings.TrimPrefix(callable, "@composer "), args)
			return 0, d.run(e, callable, d.picoCommand()+" "+exec)
		}
		d.IO.WriteErrorAt(ui.Verbose, verbose)
		return d.reference(e, callable, args)
	case runsInHost(callable), e.CommandClass != "" && callable == e.CommandClass:
		if d.PHPCode == nil {
			return 0, errors.New("Pico cannot run the PHP script " + callable + " here.")
		}
		call := *e
		call.Args = args
		return d.PHPCode.Run(d, &call, callable)
	}
	if callable == "" {
		return 0, nil
	}
	exec := callable
	if !strings.HasPrefix(callable, "@putenv ") {
		exec = d.withArgs(callable, args)
	}
	d.announce(e, exec)
	exec = d.localBinary(callable, exec)
	if name, ok := strings.CutPrefix(exec, "@putenv "); ok {
		if key, value, found := strings.Cut(name, "="); found {
			d.Env.Set(key, value)
		} else {
			d.Env.Unset(name)
		}
		return 0, nil
	}
	if pathAndArgs, ok := strings.CutPrefix(exec, "@php "); ok {
		php, err := d.phpCommand()
		if err != nil {
			return 0, err
		}
		exec = php + " " + d.phpTarget(pathAndArgs)
	} else if d.PHP != "" {
		d.Env.Set("PHP_BINARY", d.PHP)
	}
	// "composer ..." runs the running manager, even when bin-dir has its own composer.
	if rest, ok := strings.CutPrefix(exec, "composer "); ok {
		exec = d.picoCommand() + " " + rest
	}
	return 0, d.run(e, callable, exec)
}

var (
	noAdditionalArgs = lazyregexp.New(` ?@no_additional_args`)
	bareCommand      = lazyregexp.New(`^[^'"\t\n\v\f\r /\\]+`)
)

// withArgs adds the escaped user arguments in place of @additional_args, or at the end.
func (d *Dispatcher) withArgs(command string, args []string) string {
	escaped := make([]string, len(args))
	for i, arg := range args {
		escaped[i] = Escape(arg)
	}
	joined := strings.Join(escaped, " ")
	if strings.Contains(command, "@additional_args") {
		return strings.ReplaceAll(command, "@additional_args", joined)
	}
	if joined == "" {
		return command
	}
	return command + " " + joined
}

// announce prints the command a shell listener runs: "> event: command" with -v, "> command" otherwise
// unless the user ran the script by its own name.
func (d *Dispatcher) announce(e *Event, exec string) {
	text := ""
	switch {
	case e.Name == ExecEvent:
		return
	case d.IO.Verbosity >= ui.Verbose:
		text = "> " + e.Name + ": " + exec
	case e.AliasInput == nil:
		text = "> " + exec
	default:
		return
	}
	d.IO.Emit(ui.Event{Kind: ui.EventScript, Text: text, ScriptEvent: e.Name, Script: exec})
}

// localBinary runs a root package bin by its name with the caller its shebang names.
func (d *Dispatcher) localBinary(callable, exec string) string {
	quoted := regexp.QuoteMeta(callable)
	pattern, err := regexp.Compile(`\b` + quoted + `$`)
	if err != nil {
		return exec
	}
	for _, bin := range d.Binaries {
		if pattern.MatchString(bin) {
			caller, err := binary.DetermineCaller(filepath.Join(d.Dir, bin))
			if err != nil {
				caller = "php"
			}
			return regexp.MustCompile(`^`+quoted).ReplaceAllLiteralString(exec, caller+" "+bin)
		}
	}
	return exec
}

// reference runs @name: the referenced script with the fixed and user arguments.
func (d *Dispatcher) reference(e *Event, callable string, additional []string) (int, error) {
	script := splitScriptArgs(callable[1:])
	name := ""
	if len(script) > 0 {
		name, script = script[0], script[1:]
	}
	var args, aliasArgs []string
	aliasInput := ""
	if e.AliasInput != nil {
		aliasInput = *e.AliasInput
	}
	hasAdditional := slices.Contains(script, "@additional_args")
	for _, arg := range script {
		if arg == "@additional_args" {
			args = append(args, additional...)
			aliasArgs = append(aliasArgs, aliasInput)
			continue
		}
		args = append(args, arg)
		aliasArgs = append(aliasArgs, Escape(arg))
	}
	if !hasAdditional {
		args = append(args, additional...)
		aliasArgs = append(aliasArgs, aliasInput)
	}
	var flagInput *string
	if e.AliasInput != nil {
		joined := strings.Join(aliasArgs, " ")
		flagInput = &joined
	}
	if !d.HasListeners(name) {
		d.IO.Notify(ui.Quiet, ui.Warning("<warning>You made a reference to a non-existent script "+callable+"</warning>",
			"No script named "+ui.Escape(name), ui.Escape(callable)+" refers to a script that "+ui.Escape(ui.ManifestName())+" doesn't define."))
	}
	code, err := d.Dispatch(&Event{Name: name, DevMode: e.DevMode, Args: args, AliasInput: flagInput, Optimize: e.Optimize, Originating: e})
	var failed *ExecutionError
	if errors.As(err, &failed) {
		d.IO.Notify(ui.Quiet, ui.Failure("<error>Script "+callable+" was called via "+e.Name+"</error>",
			"Script "+ui.Escape(callable)+" failed", "The "+ui.Escape(e.Name)+" script called it."))
	}
	return code, err
}

// picoCommand is the escaped path of the running Pico, which replaces Composer's PHP and COMPOSER_BINARY.
func (d *Dispatcher) picoCommand() string {
	return Escape(d.Pico)
}

// phpCommand is getPhpExecCommand: the PHP binary with Composer's ini settings.
func (d *Dispatcher) phpCommand() (string, error) {
	if d.PHP == "" {
		return "", errors.New("Failed to locate PHP binary to execute ")
	}
	ini := map[string]string{}
	if d.PHPIni != nil {
		values, err := d.PHPIni()
		if err != nil {
			return "", err
		}
		ini = values
	}
	return Escape(d.PHP) +
		" -d allow_url_fopen=" + Escape(ini["allow_url_fopen"]) +
		" -d disable_functions=" + Escape(ini["disable_functions"]) +
		" -d memory_limit=" + Escape(memoryLimit(ini["memory_limit"], d.Env)), nil
}

// phpTarget finds a bare script name on PATH when it is not a file in the working directory, so
// "@php phpunit" runs the phpunit on PATH.
func (d *Dispatcher) phpTarget(pathAndArgs string) string {
	match := bareCommand.FindString(pathAndArgs)
	if match == "" || fsutil.Exists(filepath.Join(d.Dir, match)) {
		return pathAndArgs
	}
	found, ok := findExecutable(match, d.Env, d.Dir)
	if !ok {
		return pathAndArgs
	}
	return found + pathAndArgs[len(match):]
}

// memoryLimit is the memory_limit Composer's bin/composer sets: COMPOSER_MEMORY_LIMIT, or at least 1536M.
func memoryLimit(current string, env *Environment) string {
	if limit := env.Get("COMPOSER_MEMORY_LIMIT"); phpjson.Truthy(limit) {
		return limit
	}
	current = strings.TrimSpace(current)
	if current != "-1" && memoryBytes(current) < 1536*1024*1024 {
		return "1536M"
	}
	return current
}

// memoryBytes reads a memory_limit value as bin/composer does: its last letter multiplies the number.
func memoryBytes(value string) int64 {
	unit := ""
	if value != "" {
		unit = strings.ToLower(value[len(value)-1:])
	}
	number := phpjson.ToInt(value)
	switch unit {
	case "g":
		number *= 1024
		fallthrough
	case "m":
		number *= 1024
		fallthrough
	case "k":
		number *= 1024
	}
	return number
}

// ensureBinDirIsInPath puts bin-dir at the front of PATH, so scripts find the packages' binaries.
func (d *Dispatcher) ensureBinDirIsInPath() error {
	name := "PATH"
	if _, ok := d.Env.Lookup("PATH"); !ok {
		if _, ok := d.Env.Lookup("Path"); ok {
			name = "Path"
		}
	}
	info, err := os.Stat(d.BinDir)
	if err != nil || !info.IsDir() {
		return nil //nolint:nilerr // Composer only adds a bin-dir that exists.
	}
	binDir, err := filepath.EvalSymlinks(d.BinDir)
	if err != nil {
		return nil //nolint:nilerr // realpath() failing leaves PATH alone too.
	}
	binDir, _ = filepath.Abs(binDir)
	current := d.Env.Get(name)
	separator := string(os.PathListSeparator)
	present := regexp.MustCompile(`(^|` + regexp.QuoteMeta(separator) + `)` + regexp.QuoteMeta(binDir) + `($|` + regexp.QuoteMeta(separator) + `)`)
	if !present.MatchString(current) {
		d.Env.Set(name, binDir+separator+current)
	}
	return nil
}
