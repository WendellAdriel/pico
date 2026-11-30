package script

import (
	"encoding/json"
	"strconv"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/resolve"
)

// EventPackages are a package or installer event's packages. The host sends them as EventData's
// Operation, Operations, Local, Present and Result.
type EventPackages struct {
	Local           []packages.Interface
	Operation       resolve.Operation
	Operations      []resolve.Operation
	Present, Result []packages.Interface
}

// packageRefs numbers the packages sent to one PHP process. A package's dump crosses once and later
// events name it by number, so the host reuses the object it loaded, as Composer shares one.
type packageRefs struct {
	sent map[packages.Interface]sentPackage
	next int
	// fresh holds the dumps numbered since the last take.
	fresh map[int]json.RawMessage
}

type sentPackage struct {
	id    int
	state packageState
}

// packageState is what Go changes on a package after loading it. A change sends a new dump.
type packageState struct {
	source, distURL, sourceURL string
	extra, options             *phpjson.Array
}

func stateOf(pkg packages.Interface) packageState {
	data := pkg.Data()
	return packageState{source: deref(data.InstallationSource), distURL: deref(data.DistURL), sourceURL: deref(data.SourceURL),
		extra: data.Extra, options: data.TransportOptions}
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// encode fills the event's package fields from its EventPackages.
func (r *packageRefs) encode(data *EventData) {
	event := data.Shared
	if event == nil {
		return
	}
	if event.Operation != nil {
		data.Operation = r.operation(event.Operation)
	}
	for _, other := range event.Operations {
		if encoded := r.operation(other); encoded != nil {
			data.Operations = append(data.Operations, encoded)
		}
	}
	data.Local = r.refs(event.Local)
	data.Present = r.refs(event.Present)
	data.Result = r.refs(event.Result)
}

func (r *packageRefs) refs(list []packages.Interface) []json.RawMessage {
	if list == nil {
		return nil
	}
	encoded := make([]json.RawMessage, 0, len(list))
	for _, pkg := range list {
		encoded = append(encoded, r.ref(pkg))
	}
	return encoded
}

// operation is an operation as the host rebuilds it.
func (r *packageRefs) operation(operation resolve.Operation) json.RawMessage {
	var value map[string]json.RawMessage
	switch op := operation.(type) {
	case resolve.InstallOperation:
		value = map[string]json.RawMessage{"kind": json.RawMessage(`"install"`), "package": r.ref(op.Package)}
	case resolve.UpdateOperation:
		value = map[string]json.RawMessage{"kind": json.RawMessage(`"update"`), "initial": r.ref(op.Initial), "target": r.ref(op.Target)}
	case resolve.UninstallOperation:
		value = map[string]json.RawMessage{"kind": json.RawMessage(`"uninstall"`), "package": r.ref(op.Package)}
	case resolve.MarkAliasInstalledOperation:
		value = map[string]json.RawMessage{"kind": json.RawMessage(`"markAliasInstalled"`), "package": r.ref(op.Package)}
	case resolve.MarkAliasUninstalledOperation:
		value = map[string]json.RawMessage{"kind": json.RawMessage(`"markAliasUninstalled"`), "package": r.ref(op.Package)}
	default:
		return nil
	}
	data, _ := json.Marshal(value)
	return data
}

// ref names a package by number. An alias names its package's number and its own version.
func (r *packageRefs) ref(pkg packages.Interface) json.RawMessage {
	alias, isAlias := pkg.(*packages.Alias)
	if isAlias {
		pkg = alias.AliasOf()
	}
	state := stateOf(pkg)
	sent, ok := r.sent[pkg]
	if !ok || sent.state != state {
		if r.sent == nil {
			r.sent, r.fresh = map[packages.Interface]sentPackage{}, map[int]json.RawMessage{}
		}
		r.next++
		sent = sentPackage{id: r.next, state: state}
		r.sent[pkg] = sent
		r.fresh[sent.id] = dumpPackage(pkg)
	}
	if !isAlias {
		return json.RawMessage(`{"ref":` + strconv.Itoa(sent.id) + `}`)
	}
	data, _ := json.Marshal(map[string]any{"ref": sent.id, "alias": alias.Version(), "prettyAlias": alias.PrettyVersion(), "rootAlias": alias.RootPackageAlias})
	return data
}

// take returns the dumps numbered since the last take, which the next event sends.
func (r *packageRefs) take() map[int]json.RawMessage {
	fresh := r.fresh
	if len(fresh) > 0 {
		r.fresh = map[int]json.RawMessage{}
	}
	return fresh
}

func dumpPackage(pkg packages.Interface) json.RawMessage {
	encoded, err := phpjson.Encode(packages.Dump(pkg), 0)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return json.RawMessage(encoded)
}
