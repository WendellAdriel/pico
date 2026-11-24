package script

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"

	"github.com/WendellAdriel/pico/internal/composerruntime"
	"github.com/WendellAdriel/pico/internal/php"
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
		Env     json.RawMessage `json:"env"`
		Timeout int             `json:"timeout"`
	}
	event, err := eventData(e)
	if err != nil {
		return 0, err
	}
	err = h.call(d.context(), "scripts.run", map[string]any{
		"event": event, "callable": callable, "env": envMap(d.Env), "timeout": d.Timeout,
	}, &result)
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
	return result.Code, nil
}

func (h *Host) call(ctx context.Context, method string, params, result any) error {
	if h.answering != nil {
		return h.answering.Call(ctx, method, params, result)
	}
	return h.bridge.Call(ctx, method, params, result)
}

// Close stops the host.
func (h *Host) Close() error {
	if h.bridge == nil {
		return nil
	}
	return h.bridge.Close()
}

// CommandClass implements CommandClasses with the class loaded by the root package's autoloader.
func (h *Host) CommandClass(d *Dispatcher, name, class string) (string, bool, error) {
	if err := h.start(d); err != nil {
		return "", false, err
	}
	var result struct {
		Command     bool   `json:"command"`
		Description string `json:"description"`
	}
	err := h.call(d.context(), "scripts.commandClass", map[string]any{"name": name, "class": class}, &result)
	return result.Description, result.Command, err
}

func (h *Host) start(d *Dispatcher) error {
	if h.bridge != nil {
		return nil
	}
	if d.PHP == "" {
		return errors.New("PHP is needed to run the PHP scripts of this project, and Pico found none. Install PHP or set PHP_BINARY.")
	}
	paths, err := composerruntime.Install(h.RuntimeDir)
	if err != nil {
		return err
	}
	bridge, err := php.Start(d.context(), php.Options{
		PHP: d.PHP, Script: paths.Host, Dir: d.Dir, Environ: d.Env.List(),
		Stdin: h.Stdin, Stdout: h.Stdout, Stderr: h.Stderr,
		Handlers: map[string]php.Handler{
			"scripts.started":  h.started,
			"scripts.dispatch": h.dispatch,
			"io.writeError":    h.writeError,
		},
	})
	if err != nil {
		return err
	}
	h.bridge = bridge
	return bridge.Call(d.context(), "composer.boot", map[string]any{
		"runtime": paths.Composer, "project": d.Dir, "argv": []string{"composer"}, "scripts": true,
		"verbosity": int(d.IO.Verbosity), "decorated": d.IO.OutDecorated, "interactive": d.Interactive,
	}, nil)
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
	}
	if err := json.Unmarshal(params, &call); err != nil {
		return nil, err
	}
	d, e, answering := h.dispatcher, h.event, h.answering
	h.answering = s
	defer func() { h.dispatcher, h.event, h.answering = d, e, answering }()
	code, err := d.Dispatch(&Event{Name: call.Name, DevMode: call.Dev, Args: call.Args, AliasInput: call.AliasInput})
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

func eventData(e *Event) (map[string]any, error) {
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
		originating, err := eventData(e.Originating)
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
		data["data"] = described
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
