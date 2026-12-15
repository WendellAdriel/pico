package project

import (
	"encoding/json"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/script"
)

// scriptEvents dispatches the installer's lifecycle events to the root package's scripts. local is the
// installed repository that script events show plugins.
type scriptEvents struct {
	d     *script.Dispatcher
	local repository.Repository
}

// events is the installer's event dispatcher.
func (p *Project) events() (*scriptEvents, error) {
	d, err := p.Scripts()
	if err != nil {
		return nil, err
	}
	return &scriptEvents{d: d, local: p.Local}, nil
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
	_, err := s.d.Dispatch(&script.Event{Name: name, DevMode: devMode, Data: s.scriptData()})
	return err
}

// scriptData shows a script event's listeners the installed repository in its order in memory, as
// Composer's is: installed.json sorts by name, but an install appends each package it adds.
func (s *scriptEvents) scriptData() func() (*script.EventData, error) {
	return func() (*script.EventData, error) {
		installed, err := repository.CanonicalPackages(s.local)
		if err != nil {
			return nil, err
		}
		names := make([]string, len(installed))
		for i, pkg := range installed {
			names[i] = pkg.Name()
		}
		return &script.EventData{Kind: "script", LocalNames: &names}, nil
	}
}

func (s *scriptEvents) Installer(name string, devMode, executeOperations bool, present, result []packages.Interface) error {
	_, err := s.d.Dispatch(&script.Event{Name: name, DevMode: devMode, Data: func() (*script.EventData, error) {
		return &script.EventData{Kind: "installer", ExecuteOperations: executeOperations,
			Shared: &script.EventPackages{Present: present, Result: result}}, nil
	}})
	return err
}

func (s *scriptEvents) Package(name string, devMode bool, local resolve.LocalRepository, operations []resolve.Operation, operation resolve.Operation) error {
	_, err := s.d.Dispatch(&script.Event{Name: name, DevMode: devMode, Operation: operation.Show(false), Data: func() (*script.EventData, error) {
		installed, err := repository.CanonicalPackages(local)
		if err != nil {
			return nil, err
		}
		data := &script.EventData{Kind: "package", ExecuteOperations: true,
			Shared: &script.EventPackages{Local: installed, Operation: operation, Operations: operations}}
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
	_, err := s.d.Dispatch(&script.Event{Name: event, DevMode: devMode, Optimize: &optimize, Data: s.scriptData()})
	return err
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

// DispatchScript is EventDispatcher::dispatchScript for a command event, such as pre-status-cmd.
func (p *Project) DispatchScript(name string, devMode bool) error {
	events, err := p.events()
	if err != nil {
		return err
	}
	return events.Script(name, devMode)
}
