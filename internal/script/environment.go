package script

import (
	"maps"
	"runtime"
	"slices"
	"strings"
)

// Environment is the environment scripts run with. @putenv and Composer's own variables change it for
// every later script, as Platform::putEnv changes the PHP process's environment.
type Environment struct {
	vars []string
	// windows compares names without case, as Windows does.
	windows bool
}

// NewEnvironment copies environ, a list of KEY=value pairs.
func NewEnvironment(environ []string) *Environment {
	return &Environment{vars: append([]string(nil), environ...), windows: runtime.GOOS == "windows"}
}

func (e *Environment) index(name string) int {
	for i := len(e.vars) - 1; i >= 0; i-- {
		key, _, _ := strings.Cut(e.vars[i], "=")
		if key == name || e.windows && strings.EqualFold(key, name) {
			return i
		}
	}
	return -1
}

// Lookup returns a variable's value and whether it is set.
func (e *Environment) Lookup(name string) (string, bool) {
	i := e.index(name)
	if i < 0 {
		return "", false
	}
	_, value, _ := strings.Cut(e.vars[i], "=")
	return value, true
}

// Get returns a variable's value, "" when it is not set.
func (e *Environment) Get(name string) string {
	value, _ := e.Lookup(name)
	return value
}

// Set sets a variable, keeping its place when it was set before.
func (e *Environment) Set(name, value string) {
	if i := e.index(name); i >= 0 {
		e.vars[i] = name + "=" + value
		return
	}
	e.vars = append(e.vars, name+"="+value)
}

// Unset removes a variable.
func (e *Environment) Unset(name string) {
	for i := e.index(name); i >= 0; i = e.index(name) {
		e.vars = append(e.vars[:i], e.vars[i+1:]...)
	}
}

// List returns the environment as KEY=value pairs.
func (e *Environment) List() []string {
	return append([]string(nil), e.vars...)
}

// Replace makes the environment equal to values, keeping the order of the variables that stay.
func (e *Environment) Replace(values map[string]string) {
	kept := e.vars[:0]
	seen := map[string]bool{}
	for _, pair := range e.vars {
		name, _, _ := strings.Cut(pair, "=")
		if value, ok := values[name]; ok && !seen[name] {
			kept = append(kept, name+"="+value)
			seen[name] = true
		}
	}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		if !seen[name] {
			kept = append(kept, name+"="+values[name])
		}
	}
	e.vars = kept
}

// DevModeValue is COMPOSER_DEV_MODE's value for a run with or without dev packages.
func DevModeValue(devMode bool) string {
	if devMode {
		return "1"
	}
	return "0"
}
