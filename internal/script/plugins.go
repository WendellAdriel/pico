package script

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/WendellAdriel/pico/internal/php"
)

// PluginListener is one plugin listener of a dispatch, in Composer's order.
type PluginListener struct {
	Priority int `json:"priority"`
	// Label is "Class->method", which -v prints before the call, or nil for a closure.
	Label *string `json:"label"`
}

// Change is a change a plugin made to state Go holds. Kind is config, repositories, installers, root or
// unsupported; the values are JSON in Composer's formats.
type Change struct {
	Kind   string `json:"kind"`
	Plugin string `json:"plugin"`
	// Change describes an unsupported change.
	Change     string                     `json:"change"`
	Config     map[string]json.RawMessage `json:"config"`
	Prepend    []json.RawMessage          `json:"prepend"`
	Append     []json.RawMessage          `json:"append"`
	Installers []string                   `json:"installers"`
	Removed    []string                   `json:"removed"`
	Root       map[string]json.RawMessage `json:"root"`
	// Package and Extra are an installed package's name and the extra a plugin gave it.
	Package string          `json:"package"`
	Extra   json.RawMessage `json:"extra"`
}

// TrustRequest is PluginManager::isPluginAllowed's question.
type TrustRequest struct {
	Package  string `json:"package"`
	Global   bool   `json:"global"`
	Optional bool   `json:"optional"`
	Prompt   bool   `json:"prompt"`
}

// PluginOptions are what the host loads plugins with.
type PluginOptions struct {
	// Argv is the command line Composer's Application would see.
	Argv []string
	// Disable is false, true, "local" or "global", as Composer's disablePlugins.
	Disable any
	// Global is set when the project is the global COMPOSER_HOME project.
	Global bool
	// Installed loads the installed plugins and dispatches init; a host started for a plugin the
	// transaction installs does neither.
	Installed bool
	// Trust answers whether a plugin may run, prompting the user when Composer would.
	Trust func(TrustRequest) (bool, error)
	// Apply syncs the plugins' changes to Go; it fails for a change Pico cannot apply.
	Apply func([]Change) error
}

// pluginState is what the host reports after any plugin code ran.
type pluginState struct {
	Listening []string `json:"listening"`
	Changes   []Change `json:"changes"`
}

// PluginCommand is a command a plugin provides.
type PluginCommand struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Aliases     []string `json:"aliases"`
	Hidden      bool     `json:"hidden"`
	Class       string   `json:"class"`
	Help        string   `json:"help"`
	Usages      []string `json:"usages"`
	// Definition is the command's own arguments and options, without the application's.
	Definition struct {
		Arguments []PluginArgument `json:"arguments"`
		Options   []PluginOption   `json:"options"`
	} `json:"definition"`
}

// PluginArgument is an argument of a plugin command. Default is the PHP value as JSON.
type PluginArgument struct {
	Name        string          `json:"name"`
	Required    bool            `json:"required"`
	Array       bool            `json:"array"`
	Description string          `json:"description"`
	Default     json.RawMessage `json:"default"`
}

// PluginOption is an option of a plugin command. Default is the PHP value as JSON.
type PluginOption struct {
	Name          string          `json:"name"`
	Shortcut      string          `json:"shortcut"`
	AcceptValue   bool            `json:"acceptValue"`
	ValueRequired bool            `json:"valueRequired"`
	Array         bool            `json:"array"`
	Negatable     bool            `json:"negatable"`
	Description   string          `json:"description"`
	Default       json.RawMessage `json:"default"`
}

// LoadPlugins activates the installed plugins and dispatches init. It returns the plugin commands.
func (h *Host) LoadPlugins(d *Dispatcher, opts PluginOptions) ([]PluginCommand, error) {
	resume := d.IO.Pause()
	defer resume()
	if err := h.start(d); err != nil {
		return nil, err
	}
	// A command that loads its project again gets a new Composer, as resetComposer does.
	if h.booted != d {
		if err := h.boot(d); err != nil {
			return nil, err
		}
	}
	h.pluginOptions = &opts
	// Plugins dispatch init while they load, so the dispatcher must reach them already.
	d.Plugins = h
	var result struct {
		pluginState
		Commands []PluginCommand `json:"commands"`
	}
	disable := opts.Disable
	if disable == nil {
		disable = false
	}
	err := h.callPlugins(d, "plugins.load", map[string]any{"argv": opts.Argv, "disable": disable, "global": opts.Global, "installed": opts.Installed}, &result)
	if err != nil {
		// A plugin that fails to load shows Composer's message, without the PHP exception class.
		var remote *php.RemoteError
		if errors.As(err, &remote) {
			return nil, pluginError("", remote)
		}
		return nil, err
	}
	if err := h.report(result.pluginState); err != nil {
		return nil, err
	}
	return result.Commands, nil
}

// ErrMissingProject is a plugin command run outside any project requiring the project.
var ErrMissingProject = errors.New("the plugin command needs a project")

// RunCommand runs a plugin command with the command line Pico got, and returns its exit code. Outside a
// project, the host runs it as Composer does without one.
func (h *Host) RunCommand(d *Dispatcher, name string, argv []string, inProject bool) (int, error) {
	resume := d.IO.Pause()
	defer resume()
	var code int
	if err := h.callPlugins(d, "commands.run", map[string]any{"name": name, "argv": argv, "project": inProject}, &code); err != nil {
		if h.missingProject {
			// The host exited as Composer does there, so the next call starts a new one.
			h.missingProject = false
			_ = h.Close()
			return 0, ErrMissingProject
		}
		var remote *php.RemoteError
		if errors.As(err, &remote) {
			return 0, pluginError("", remote)
		}
		return 0, err
	}
	return code, nil
}

// Register activates a plugin package Pico just installed, as PluginInstaller::install does. local is
// the installed repository, which the plugin's autoloader is built from.
func (h *Host) Register(d *Dispatcher, pkg json.RawMessage, local []json.RawMessage, argv []string) error {
	return h.pluginCall(d, "plugins.register", map[string]any{"package": pkg, "local": local, "argv": argv})
}

// Deactivate deactivates a plugin package before an update replaces it.
func (h *Host) Deactivate(d *Dispatcher, pkg json.RawMessage) error {
	return h.pluginCall(d, "plugins.deactivate", map[string]any{"package": pkg})
}

// DeactivateInstalled deactivates the loaded plugins, as require and remove do before they load the
// project again.
func (h *Host) DeactivateInstalled(d *Dispatcher) error {
	return h.pluginCall(d, "plugins.deactivateInstalled", map[string]any{})
}

// Uninstall tells a plugin package it is being removed, before Pico removes its files.
func (h *Host) Uninstall(d *Dispatcher, pkg json.RawMessage) error {
	return h.pluginCall(d, "plugins.uninstall", map[string]any{"package": pkg})
}

// RegisteredPlugins are the names of the plugin packages the host activated, as getRegisteredPlugins
// gives them.
func (h *Host) RegisteredPlugins(d *Dispatcher) ([]string, error) {
	var names []string
	err := h.call(d.context(), "plugins.registered", map[string]any{}, &names)
	return names, err
}

// Loaded reports whether the plugins are loaded for the dispatcher's project.
func (h *Host) Loaded(d *Dispatcher) bool {
	return h.pluginOptions != nil && h.bridge != nil && h.booted == d
}

func (h *Host) pluginCall(d *Dispatcher, method string, params map[string]any) error {
	resume := d.IO.Pause()
	defer resume()
	var state pluginState
	if err := h.callPlugins(d, method, params, &state); err != nil {
		var remote *php.RemoteError
		if errors.As(err, &remote) {
			return pluginError("", remote)
		}
		return err
	}
	return h.report(state)
}

// callPlugins makes a call in which plugin code runs. A Go error raised while PHP waited, such as a
// plugin the user did not trust, fails the call in place of the exception that crossed the bridge.
func (h *Host) callPlugins(d *Dispatcher, method string, params, result any) error {
	previous := h.dispatcher
	h.dispatcher = d
	defer func() { h.dispatcher = previous }()
	h.depth++
	err := h.call(d.context(), method, params, result)
	h.depth--
	if failed := h.failed; failed != nil {
		h.failed = nil
		var remote *php.RemoteError
		if errors.As(err, &remote) {
			return failed
		}
	}
	return err
}

// reportFor reports the plugin state of d's Composer object. A slot's object is the plugin's own, so Go
// keeps its listened events and leaves its project as it is.
func (h *Host) reportFor(d *Dispatcher, state pluginState) error {
	slot, err := h.slot(h.slotOf(d))
	if slot == nil || err != nil {
		return h.report(state)
	}
	if state.Listening != nil {
		slot.listening = state.Listening
	}
	return nil
}

// report applies the changes plugins made and records the events they listen to.
func (h *Host) report(state pluginState) error {
	if state.Listening != nil {
		h.listening = state.Listening
	}
	if len(state.Changes) == 0 || h.pluginOptions == nil || h.pluginOptions.Apply == nil {
		return nil
	}
	err := h.pluginOptions.Apply(state.Changes)
	if err != nil && h.depth > 0 {
		h.failed = err
	}
	return err
}

// Listening implements PluginDispatcher.
func (h *Host) Listening(name string) bool { return slices.Contains(h.listening, name) }

// Begin implements PluginDispatcher.
func (h *Host) Begin(d *Dispatcher, e *Event) (int, []PluginListener, error) {
	params := h.inSlot(d, map[string]any{})
	if e.id != 0 {
		params["eventId"] = e.id
	} else {
		event, err := h.eventData(e)
		if err != nil {
			return 0, nil, err
		}
		params["event"] = event
	}
	var result struct {
		ID        int              `json:"id"`
		Listeners []PluginListener `json:"listeners"`
	}
	if err := h.call(d.context(), "events.begin", params, &result); err != nil {
		return 0, nil, err
	}
	return result.ID, result.Listeners, nil
}

// Call implements PluginDispatcher.
func (h *Host) Call(d *Dispatcher, e *Event, id, index int) (int, bool, error) {
	resume := d.IO.Pause()
	defer resume()
	previous, previousEvent := h.dispatcher, h.event
	h.dispatcher, h.event = d, e
	defer func() { h.dispatcher, h.event = previous, previousEvent }()
	var result struct {
		pluginState
		Code    int  `json:"code"`
		Stopped bool `json:"stopped"`
	}
	if err := h.callPlugins(d, "events.call", h.inSlot(d, map[string]any{"id": id, "index": index}), &result); err != nil {
		var remote *php.RemoteError
		if errors.As(err, &remote) {
			return 0, false, pluginError(e.Name, remote)
		}
		return 0, false, err
	}
	return result.Code, result.Stopped, h.reportFor(d, result.pluginState)
}

// End implements PluginDispatcher.
func (h *Host) End(d *Dispatcher, id int) (json.RawMessage, error) {
	var result struct {
		pluginState
		Result json.RawMessage `json:"result"`
	}
	if err := h.call(d.context(), "events.end", h.inSlot(d, map[string]any{"id": id}), &result); err != nil {
		return nil, err
	}
	return result.Result, h.reportFor(d, result.pluginState)
}

// allowed answers PicoPluginManager::isPluginAllowed. A plugin Pico blocks is reported with Pico's error
// once the call that loaded it returns.
func (h *Host) allowed(_ context.Context, _ *php.Session, params json.RawMessage) (any, error) {
	var request struct {
		TrustRequest
		Composer int `json:"composer"`
	}
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, err
	}
	trust := func(TrustRequest) (bool, error) { return false, nil }
	if h.pluginOptions != nil && h.pluginOptions.Trust != nil {
		trust = h.pluginOptions.Trust
	}
	slot, err := h.slot(request.Composer)
	if err != nil {
		return nil, err
	}
	if slot != nil && slot.trust != nil {
		trust = slot.trust
	}
	allowed, err := trust(request.TrustRequest)
	if err != nil {
		h.failed = err
		return map[string]any{"blocked": err.Error()}, nil //nolint:nilerr // The caller returns h.failed once PHP stops.
	}
	return map[string]any{"allowed": allowed}, nil
}

// PluginError is an exception a plugin listener threw.
type PluginError struct {
	Event  string
	Remote *php.RemoteError
}

func (e *PluginError) Error() string { return e.Remote.Message }

func (e *PluginError) Unwrap() error { return e.Remote }

// pluginError is the error for an exception plugin code threw. A script the plugin dispatched that failed ends the
// command with the script's code and has already said so.
func pluginError(event string, remote *php.RemoteError) error {
	if remote.Class == scriptExecutionException {
		return &ExecutionError{Code: remote.Code, Event: event}
	}
	return &PluginError{Event: event, Remote: remote}
}

// missing records that a plugin command required the project outside any, just before the host exits.
func (h *Host) missing(context.Context, *php.Session, json.RawMessage) (any, error) {
	h.missingProject = true
	return nil, nil
}
