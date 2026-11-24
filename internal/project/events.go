package project

import (
	"encoding/json"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/script"
)

// scriptEvents dispatches the installer's lifecycle events to the root package's scripts.
type scriptEvents struct{ d *script.Dispatcher }

// events is the installer's event dispatcher.
func (p *Project) events() (*scriptEvents, error) {
	d, err := p.Scripts()
	if err != nil {
		return nil, err
	}
	return &scriptEvents{d: d}, nil
}

// installEvents are the events an install from the lock dispatches.
var installEvents = []string{"pre-install-cmd", "post-install-cmd", "pre-operations-exec", "pre-autoload-dump", "post-autoload-dump"}

// listening reports whether a script listens to any of the events.
func (s *scriptEvents) listening(events []string) bool {
	for _, name := range events {
		if s.d.Listens(name) {
			return true
		}
	}
	return false
}

// Script dispatches a command event. Installer::run sets COMPOSER_DEV_MODE before the pre event.
func (s *scriptEvents) Script(name string, devMode bool) error {
	if name == "pre-install-cmd" || name == "pre-update-cmd" {
		s.d.Env.Set("COMPOSER_DEV_MODE", script.DevModeValue(devMode))
	}
	_, err := s.d.Dispatch(&script.Event{Name: name, DevMode: devMode})
	return err
}

func (s *scriptEvents) Installer(name string, devMode, executeOperations bool, present, result []packages.Interface) error {
	_, err := s.d.Dispatch(&script.Event{Name: name, DevMode: devMode, Data: func() (*script.EventData, error) {
		return &script.EventData{Kind: "installer", Present: dumpAll(present), Result: dumpAll(result), ExecuteOperations: executeOperations}, nil
	}})
	return err
}

func (s *scriptEvents) Package(name string, devMode bool, local resolve.LocalRepository, operations []resolve.Operation, operation resolve.Operation) error {
	_, err := s.d.Dispatch(&script.Event{Name: name, DevMode: devMode, Operation: operation.Show(false), Data: func() (*script.EventData, error) {
		installed, err := repository.CanonicalPackages(local)
		if err != nil {
			return nil, err
		}
		data := &script.EventData{Kind: "package", Operation: dumpOperation(operation), Local: dumpAll(installed), ExecuteOperations: true}
		for _, other := range operations {
			if dumped := dumpOperation(other); dumped != nil {
				data.Operations = append(data.Operations, dumped)
			}
		}
		return data, nil
	}})
	return err
}

// autoloadScripts dispatches pre-autoload-dump and post-autoload-dump, setting COMPOSER_DEV_MODE first
// when nothing set it, as AutoloadGenerator::dump does.
func (s *scriptEvents) autoloadScripts(event string, devMode, optimize bool) error {
	if _, set := s.d.Env.Lookup("COMPOSER_DEV_MODE"); !set {
		s.d.Env.Set("COMPOSER_DEV_MODE", script.DevModeValue(devMode))
	}
	_, err := s.d.Dispatch(&script.Event{Name: event, DevMode: devMode, Optimize: &optimize})
	return err
}

// dumpOperation is an operation as the host rebuilds it. Alias operations have no form there and are left out.
func dumpOperation(operation resolve.Operation) json.RawMessage {
	var value map[string]json.RawMessage
	switch op := operation.(type) {
	case resolve.InstallOperation:
		value = map[string]json.RawMessage{"kind": json.RawMessage(`"install"`), "package": dumpPackage(op.Package)}
	case resolve.UpdateOperation:
		value = map[string]json.RawMessage{"kind": json.RawMessage(`"update"`), "initial": dumpPackage(op.Initial), "target": dumpPackage(op.Target)}
	case resolve.UninstallOperation:
		value = map[string]json.RawMessage{"kind": json.RawMessage(`"uninstall"`), "package": dumpPackage(op.Package)}
	default:
		return nil
	}
	data, _ := json.Marshal(value)
	return data
}

func dumpAll(list []packages.Interface) []json.RawMessage {
	dumped := make([]json.RawMessage, 0, len(list))
	for _, pkg := range list {
		dumped = append(dumped, dumpPackage(pkg))
	}
	return dumped
}

func dumpPackage(pkg packages.Interface) json.RawMessage {
	encoded, err := phpjson.Encode(packages.Dump(pkg), 0)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return json.RawMessage(encoded)
}
