package script

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/composerruntime"
	"github.com/WendellAdriel/pico/internal/php"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Host runs PHP listeners in the bridge host on the runtime Pico ships. The host starts with the first
// PHP listener and serves every later one of the command.
type Host struct {
	// RuntimeDir is the store folder the runtime unpacks into.
	RuntimeDir string
	Stdin      io.Reader
	Stdout     io.Writer
	Stderr     io.Writer

	bridge     *php.Bridge
	dispatcher *Dispatcher
	event      *Event
	// answering is the session of the PHP call Pico is answering, through which nested calls must go.
	answering *php.Session

	// failed is a Go error raised while PHP waited on Go, such as an untrusted plugin, which replaces the
	// exception that crosses back. depth counts the plugin calls in progress.
	pluginOptions *PluginOptions
	listening     []string
	failed        error
	depth         int
	// fileSteps performs the file work of the installer RunInstaller runs.
	fileSteps FileSteps
	// Outside performs the file work of an installer a plugin calls apart from the operations.
	Outside FileSteps
	// NestedInstall runs the installs plugins start, and installing is the install BeginInstall began.
	NestedInstall NestedInstall
	installing    *InstallerSettings
	// ExitCode, unless nil, receives the exit code of a PHP process that failed. Composer runs plugins in its own
	// process, so theirs, such as 255 after a fatal error in a shutdown function, is the command's.
	ExitCode *int
	// runtime is the unpacked Composer, and booted the dispatcher whose project the host's Composer is.
	runtime string
	booted  *Dispatcher
	// refs numbers the packages the PHP process has loaded.
	refs packageRefs
	// locks are the lock readers of the Composer objects the host built, numbered from 1.
	locks []func() (*phpjson.Array, error)
	// slots are the Composer objects plugins' Factory calls built, numbered from 1.
	slots []*composerSlot
	// missingProject is set when a plugin command required the project outside any, and the host exits.
	missingProject bool
}

// scriptExecutionException is the class a script failure crosses the bridge as, so PHP sees what Composer throws.
const scriptExecutionException = "Composer\\EventDispatcher\\ScriptExecutionException"

// CallbackError is an exception a PHP listener threw.
type CallbackError struct {
	Event, Script string
	Remote        *php.RemoteError
	// Outcome and Retry are what the failed lifecycle event leaves and the command line without scripts.
	Outcome, Retry string
}

func (e *CallbackError) Error() string {
	return e.Remote.Message
}

// Card names the script and the exception.
func (e *CallbackError) Card() ui.Card {
	card := ui.Card{Tone: ui.ToneError, Title: "Script " + ui.Escape(e.Script) + " threw " + ui.Escape(e.Remote.Class), Body: []string{
		ui.Escape(e.Remote.Message), "It ran for " + ui.Escape(e.Event) + ".",
	}}
	if e.Outcome != "" {
		card.Body = append(card.Body, e.Outcome)
		if e.Retry != "" {
			card.Try = []string{ui.Escape(e.Retry)}
		}
	}
	return card
}

// ExitCode is Symfony's exit code for an exception: its code, 1 when that is 0, at most 255.
func (e *CallbackError) ExitCode() int {
	if e.Remote.Code <= 0 {
		return 1
	}
	return min(e.Remote.Code, 255)
}

// Run implements PHPRunner.
func (h *Host) Run(d *Dispatcher, e *Event, callable string) (int, error) {
	resume := d.IO.Pause()
	defer resume()
	if err := h.start(d); err != nil {
		return 0, err
	}
	previous, previousEvent := h.dispatcher, h.event
	h.dispatcher, h.event = d, e
	defer func() { h.dispatcher, h.event = previous, previousEvent }()

	var result struct {
		Code    int             `json:"code"`
		Stopped bool            `json:"stopped"`
		Env     json.RawMessage `json:"env"`
		Timeout int             `json:"timeout"`
	}
	event, err := h.eventData(e)
	if err != nil {
		return 0, err
	}
	params := h.inSlot(d, map[string]any{"event": event, "callable": callable, "env": envMap(d.Env), "timeout": d.Timeout})
	if e.id != 0 {
		params["eventId"] = e.id
	}
	err = h.call(d.context(), "scripts.run", params, &result)
	var remote *php.RemoteError
	if errors.As(err, &remote) && remote.Class == scriptExecutionException {
		// A script the callback dispatched failed and already said so.
		return 0, &ExecutionError{Code: remote.Code, Event: e.Name, Script: callable}
	}
	if errors.As(err, &remote) {
		return 0, &CallbackError{Event: e.Name, Script: callable, Remote: remote, Outcome: failureOutcome(e), Retry: d.Retry}
	}
	if err != nil {
		return 0, err
	}
	var env map[string]string
	if json.Unmarshal(result.Env, &env) == nil {
		d.Env.Replace(env)
	}
	d.Timeout = result.Timeout
	if result.Stopped && e.stopped != nil {
		*e.stopped = true
	}
	return result.Code, nil
}

func (h *Host) call(ctx context.Context, method string, params, result any) error {
	if h.answering != nil {
		return h.answering.Call(ctx, method, params, result)
	}
	return h.bridge.Call(ctx, method, params, result)
}

// Close stops the host and records a failed exit in ExitCode. Closing a stopped host does nothing.
func (h *Host) Close() error {
	if h.bridge == nil {
		return nil
	}
	// Shutdown functions and destructors can still call Pico, for the project the host booted last.
	previous := h.dispatcher
	h.dispatcher = h.booted
	err := h.bridge.Close()
	h.dispatcher, h.bridge, h.pluginOptions = previous, nil, nil
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return err
	}
	// A signal, such as Ctrl-C, gives no code, and the command reports it itself.
	if code := exit.ExitCode(); code > 0 && h.ExitCode != nil {
		*h.ExitCode = code
	}
	return nil
}

// Release implements PHPReleaser: it stops a host that holds nothing a later call could reach, with no
// plugins, no other project's Composer object and no call in progress.
func (h *Host) Release() error {
	if h.bridge == nil || h.pluginOptions != nil || len(h.slots) > 0 || h.dispatcher != nil || h.answering != nil || h.depth > 0 {
		return nil
	}
	return h.Close()
}

// CommandClass implements CommandClasses with the class loaded by the root package's autoloader.
func (h *Host) CommandClass(d *Dispatcher, name, class, description string) (*PluginCommand, error) {
	if err := h.start(d); err != nil {
		return nil, err
	}
	var result struct {
		Command *PluginCommand `json:"command"`
	}
	err := h.call(d.context(), "scripts.commandClass", map[string]any{"name": name, "class": class, "description": description}, &result)
	return result.Command, err
}

func (h *Host) start(d *Dispatcher) error {
	if h.bridge != nil {
		return nil
	}
	if d.IO != nil {
		// Plugins write to the terminal as they activate, past IO, so a pending header goes first.
		d.IO.FlushHeader()
	}
	if d.PHP == "" {
		return errors.New("PHP is needed to run the PHP scripts of this project, and Pico found none. Install PHP or set PHP_BINARY.")
	}
	paths, err := composerruntime.Install(h.RuntimeDir)
	if err != nil {
		return err
	}
	environ, ini := withoutXdebug(d.Env)
	bridge, err := php.Start(d.context(), php.Options{
		PHP: d.PHP, Script: paths.Host, Dir: d.hostDir(), Environ: environ, Ini: ini,
		Stdin: h.Stdin, Stdout: h.Stdout, Stderr: h.Stderr,
		Handlers: map[string]php.Handler{
			"scripts.started":          h.started,
			"scripts.dispatch":         h.dispatch,
			"io.writeError":            h.writeError,
			"plugins.allowed":          h.allowed,
			"download.download":        h.fileStep("download"),
			"download.prepare":         h.fileStep("prepare"),
			"download.install":         h.fileStep("install"),
			"download.update":          h.fileStep("update"),
			"download.remove":          h.fileStep("remove"),
			"download.cleanup":         h.fileStep("cleanup"),
			"download.installBinaries": h.fileStep("installBinaries"),
			"download.removeBinaries":  h.fileStep("removeBinaries"),
			"installer.run":            h.runInstall,
			"composer.load":            h.loadComposer,
			"composer.config":          h.loadConfig,
			"lock.read":                h.readLock,
			"project.missing":          h.missing,
		},
	})
	if err != nil {
		return err
	}
	h.bridge, h.runtime, h.refs, h.locks, h.slots = bridge, paths.Composer, packageRefs{}, nil, nil
	if err := h.boot(d); err != nil {
		return err
	}
	if h.installing != nil {
		return h.BeginInstall(d, *h.installing)
	}
	return nil
}

// withoutXdebug turns Xdebug off in the host, as Composer restarts without it unless COMPOSER_ALLOW_XDEBUG
// is set. XDEBUG_MODE overrides the setting, so it is replaced, and host.php restores it for child processes.
func withoutXdebug(env *Environment) (environ, ini []string) {
	environ = env.List()
	allow, _ := env.Lookup("COMPOSER_ALLOW_XDEBUG")
	if first, _, _ := strings.Cut(allow, "|"); first != "" && first != "0" {
		return environ, nil
	}
	if mode, set := env.Lookup("XDEBUG_MODE"); set {
		environ = append(environ, "XDEBUG_MODE=off", "PICO_XDEBUG_MODE="+mode)
	}
	return environ, []string{"xdebug.mode=off"}
}

// boot creates the host's Composer for the dispatcher's project from what Go loaded.
func (h *Host) boot(d *Dispatcher) error {
	h.booted = d
	if d.Composers == nil {
		return errors.New("Pico cannot start PHP for this project: it has no loaded composer.json")
	}
	source, err := d.Composers.Composer()
	if err != nil {
		return err
	}
	return h.bridge.Call(d.context(), "composer.boot", map[string]any{
		"runtime": h.runtime, "project": h.composerData(source), "cwd": d.hostDir(), "argv": []string{"composer"},
		"verbosity": int(d.IO.Verbosity), "decorated": d.IO.OutDecorated, "interactive": d.Interactive,
	}, nil)
}

func (d *Dispatcher) hostDir() string {
	if d.HostDir != "" {
		return d.HostDir
	}
	return d.Dir
}

// started prints the callback's line once Composer's checks let it run.
func (h *Host) started(_ context.Context, _ *php.Session, params json.RawMessage) (any, error) {
	var call struct{ Event, Callable string }
	if err := json.Unmarshal(params, &call); err != nil {
		return nil, err
	}
	d, e := h.dispatcher, h.event
	text := ""
	switch {
	case d.IO.Verbosity >= ui.Verbose:
		text = "> " + call.Event + ": " + call.Callable
	case e.AliasInput == nil:
		text = "> " + call.Callable
	}
	d.IO.Emit(ui.Event{Kind: ui.EventScript, Text: text, ScriptEvent: call.Event, Script: call.Callable})
	return nil, nil
}

// dispatch runs an event a PHP listener dispatched itself, as Pico dispatches every script event. A
// failure goes back as the ScriptExecutionException Composer throws, with the script's exit code.
func (h *Host) dispatch(_ context.Context, s *php.Session, params json.RawMessage) (any, error) {
	var call struct {
		Name       string
		Dev        bool
		Args       []string
		AliasInput *string
		EventID    int
		Composer   int
	}
	if err := json.Unmarshal(params, &call); err != nil {
		return nil, err
	}
	d, e, answering := h.dispatcher, h.event, h.answering
	h.answering = s
	defer func() { h.dispatcher, h.event, h.answering = d, e, answering }()
	target := d
	if call.Composer != 0 {
		slotted, err := h.slotDispatcher(call.Composer)
		if err != nil {
			return nil, err
		}
		target = slotted
	}
	code, err := target.Dispatch(&Event{Name: call.Name, DevMode: call.Dev, Args: call.Args, AliasInput: call.AliasInput, id: call.EventID})
	var failed *ExecutionError
	if errors.As(err, &failed) {
		return nil, &php.RemoteError{Class: scriptExecutionException, Message: failed.Error(), Code: failed.Code}
	}
	var callback *CallbackError
	if errors.As(err, &callback) {
		return nil, callback.Remote
	}
	return code, err
}

func (h *Host) writeError(_ context.Context, _ *php.Session, params json.RawMessage) (any, error) {
	var call struct {
		Message   string
		Verbosity int
	}
	if err := json.Unmarshal(params, &call); err != nil {
		return nil, err
	}
	h.dispatcher.IO.WriteErrorAt(ui.Verbosity(call.Verbosity), call.Message)
	return nil, nil
}

func (d *Dispatcher) context() context.Context {
	if d.Ctx == nil {
		return context.Background()
	}
	return d.Ctx
}

func (h *Host) eventData(e *Event) (map[string]any, error) {
	data := map[string]any{"name": e.Name, "dev": e.DevMode, "args": nonNil(e.Args)}
	if e.AliasInput != nil {
		data["aliasInput"] = *e.AliasInput
	}
	if e.Optimize != nil {
		data["optimize"] = *e.Optimize
	}
	if e.CommandClass != "" {
		data["commandClass"] = e.CommandClass
	}
	if e.Originating != nil {
		originating, err := h.eventData(e.Originating)
		if err != nil {
			return nil, err
		}
		data["originating"] = originating
	}
	if e.Data != nil {
		described, err := e.Data()
		if err != nil {
			return nil, err
		}
		h.refs.encode(described)
		data["data"] = described
	}
	if fresh := h.refs.take(); len(fresh) > 0 {
		data["refs"] = fresh
	}
	return data, nil
}

func nonNil(args []string) []string {
	if args == nil {
		return []string{}
	}
	return args
}

func envMap(env *Environment) map[string]string {
	values := map[string]string{}
	for _, pair := range env.List() {
		name, value, _ := cutEnv(pair)
		values[name] = value
	}
	return values
}

func cutEnv(pair string) (string, string, bool) {
	for i := 1; i < len(pair); i++ {
		if pair[i] == '=' {
			return pair[:i], pair[i+1:], true
		}
	}
	return pair, "", false
}

// RuntimeDir is the store folder for the PHP runtime.
func RuntimeDir(storeDir, formatVersion string) string {
	return filepath.Join(storeDir, formatVersion, "php")
}
