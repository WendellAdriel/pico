package script

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/WendellAdriel/pico/internal/php"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// ComposerSource is a project Go loaded, which the host builds a Composer object from instead of
// reading the project's files itself.
type ComposerSource struct {
	// Data is what bridge/ComposerBuilder.php reads: config layers and sources, the manifest, the
	// guessed root version and the installed packages.
	Data map[string]any
	// Lock is the composer.lock data a Locker reads, nil when there is none. The host asks for it the
	// first time a plugin reads the lock.
	Lock func() (*phpjson.Array, error)
	// Scripts and Trust are the dispatcher and plugin policy of a project a plugin's Factory call loaded,
	// whose Composer object Go dispatches events for in a slot of its own. Both are nil for the host's own.
	Scripts func() (*Dispatcher, error)
	Trust   func(TrustRequest) (bool, error)
}

// composerSlot is a Composer object a plugin's Factory call built: its project's dispatcher, created on
// the first event, its plugin policy and the events its plugins listen to.
type composerSlot struct {
	scripts   func() (*Dispatcher, error)
	trust     func(TrustRequest) (bool, error)
	d         *Dispatcher
	listening []string
}

// slotPlugins runs a slot's plugin listeners: the Host's calls, with the slot's own listened events.
type slotPlugins struct {
	*Host
	slot *composerSlot
}

func (p slotPlugins) Listening(name string) bool { return slices.Contains(p.slot.listening, name) }

// ComposerLoader gives the host the projects it builds Composer objects from.
type ComposerLoader interface {
	// Composer is the dispatcher's own project.
	Composer() (*ComposerSource, error)
	// Load loads the composer.json at file fresh from disk, for a plugin's Factory::createComposer call.
	Load(file, cwd string, full bool) (*ComposerSource, error)
	// Config is Factory::createConfig for cwd: only the layers and sources.
	Config(cwd string) (*ComposerSource, error)
}

// composerData registers source's lock and returns the data the host builds from.
func (h *Host) composerData(source *ComposerSource) map[string]any {
	data := map[string]any{}
	for key, value := range source.Data {
		data[key] = value
	}
	if source.Lock != nil {
		h.locks = append(h.locks, source.Lock)
		data["lock"] = len(h.locks)
	}
	if source.Scripts != nil {
		h.slots = append(h.slots, &composerSlot{scripts: source.Scripts, trust: source.Trust})
		data["slot"] = len(h.slots)
	}
	return data
}

// slot is the Composer object PHP numbered id, nil for the host's own (0).
func (h *Host) slot(id int) (*composerSlot, error) {
	if id == 0 {
		return nil, nil
	}
	if id < 1 || id > len(h.slots) {
		return nil, errors.New("unknown Composer object")
	}
	return h.slots[id-1], nil
}

// slotDispatcher is the dispatcher of a slot's project, whose plugin listeners run in that slot.
func (h *Host) slotDispatcher(id int) (*Dispatcher, error) {
	slot, err := h.slot(id)
	if slot == nil || err != nil {
		return nil, err
	}
	if slot.d == nil {
		d, err := slot.scripts()
		if err != nil {
			return nil, err
		}
		d.Plugins = slotPlugins{Host: h, slot: slot}
		slot.d = d
	}
	return slot.d, nil
}

// slotOf is the slot whose events d dispatches, 0 for the host's own Composer object.
func (h *Host) slotOf(d *Dispatcher) int {
	for i, slot := range h.slots {
		if slot.d == d {
			return i + 1
		}
	}
	return 0
}

// inSlot adds d's slot to the params of a call about d's events, so PHP reaches the right Composer object.
func (h *Host) inSlot(d *Dispatcher, params map[string]any) map[string]any {
	if id := h.slotOf(d); id != 0 {
		params["composer"] = id
	}
	return params
}

func (h *Host) loader() (ComposerLoader, error) {
	d := h.dispatcher
	if d == nil {
		d = h.booted
	}
	if d == nil || d.Composers == nil {
		return nil, errors.New("Pico cannot build a Composer object here")
	}
	return d.Composers, nil
}

// loadComposer answers Pico's Factory::createComposer with the project at the file it names.
func (h *Host) loadComposer(_ context.Context, s *php.Session, params json.RawMessage) (any, error) {
	defer h.answerThrough(s)()
	var call struct {
		File, Cwd string
		Full      bool
	}
	if err := json.Unmarshal(params, &call); err != nil {
		return nil, err
	}
	loader, err := h.loader()
	if err != nil {
		return nil, err
	}
	source, err := loader.Load(call.File, call.Cwd, call.Full)
	if err != nil {
		return nil, err
	}
	return h.composerData(source), nil
}

// loadConfig answers Pico's Factory::createConfig.
func (h *Host) loadConfig(_ context.Context, s *php.Session, params json.RawMessage) (any, error) {
	defer h.answerThrough(s)()
	var call struct{ Cwd string }
	if err := json.Unmarshal(params, &call); err != nil {
		return nil, err
	}
	loader, err := h.loader()
	if err != nil {
		return nil, err
	}
	source, err := loader.Config(call.Cwd)
	if err != nil {
		return nil, err
	}
	return source.Data, nil
}

// readLock gives a Locker its lock data, or exists false when the project has no lock.
func (h *Host) readLock(_ context.Context, s *php.Session, params json.RawMessage) (any, error) {
	defer h.answerThrough(s)()
	var call struct{ ID int }
	if err := json.Unmarshal(params, &call); err != nil {
		return nil, err
	}
	if call.ID < 1 || call.ID > len(h.locks) {
		return nil, errors.New("unknown lock")
	}
	data, err := h.locks[call.ID-1]()
	if err != nil || data == nil {
		return map[string]any{"exists": false}, err
	}
	encoded, err := phpjson.Encode(data, phpjson.UnescapedSlashes|phpjson.UnescapedUnicode)
	if err != nil {
		return nil, err
	}
	return map[string]any{"exists": true, "data": json.RawMessage(encoded)}, nil
}

// answerThrough sends nested bridge calls through s while Go answers PHP, as a lock rebuild may download
// and dispatch events. It returns the function that restores the previous session.
func (h *Host) answerThrough(s *php.Session) func() {
	answering := h.answering
	h.answering = s
	return func() { h.answering = answering }
}
