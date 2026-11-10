// Package composerconfig resolves Composer's configuration as Composer\Config and Composer\Factory do:
// defaults, the global config.json and auth.json, the project's composer.json, and environment variables.
package composerconfig

import (
	"errors"
	"os"
	"os/user"
	"runtime"
	"slices"
	"strings"
)

// Env reads environment variables, as Platform::getEnv does. A nil Env reads the process environment.
type Env func(name string) (string, bool)

func (e Env) Get(name string) (string, bool) {
	if e == nil {
		return os.LookupEnv(name)
	}
	return e(name)
}

// truthy is PHP's truthiness of a getEnv result: unset, "" and "0" are false.
func (e Env) truthy(name string) (string, bool) {
	v, ok := e.Get(name)
	return v, ok && v != "" && v != "0"
}

// Bool is Platform::getBoolEnv: set reports whether the variable holds a value.
func (e Env) Bool(name string) (value, set bool, err error) {
	v, ok := e.Get(name)
	if !ok || v == "" {
		return false, false, nil
	}
	if !slices.Contains([]string{"0", "1", "false", "true", "off", "on"}, v) {
		return false, false, errors.New("Invalid value for " + name + ": " + v + ". Expected 0, 1, false, true, off, or on.")
	}
	return v == "1" || v == "true" || v == "on", true, nil
}

// UserDirectory is Platform::getUserDirectory.
func (e Env) UserDirectory() (string, error) {
	if home, ok := e.Get("HOME"); ok {
		return home, nil
	}
	if isWindows() {
		if home, ok := e.Get("USERPROFILE"); ok {
			return home, nil
		}
	}
	if u, err := user.Current(); err == nil && u.HomeDir != "" {
		return u.HomeDir, nil
	}
	return "", errors.New("Could not determine user directory")
}

// ExpandPath is Platform::expandPath: a leading ~/ becomes the user directory, and a leading $VAR or
// %VAR% becomes the variable's value.
func (e Env) ExpandPath(path string) (string, error) {
	if len(path) > 1 && path[0] == '~' && (path[1] == '/' || path[1] == '\\') {
		home, err := e.UserDirectory()
		return home + path[1:], err
	}
	if path == "" || (path[0] != '$' && path[0] != '%') {
		return path, nil
	}
	end := 1
	for end < len(path) && isWordByte(path[end]) {
		end++
	}
	if end == 1 {
		return path, nil
	}
	name, rest := path[1:end], path[end:]
	if path[0] == '%' {
		if rest == "" || rest[0] != '%' {
			return path, nil
		}
		rest = rest[1:]
	}
	if isWindows() && name == "HOME" {
		if home, ok := e.truthy("HOME"); ok {
			return home + rest, nil
		}
		profile, _ := e.Get("USERPROFILE")
		return profile + rest, nil
	}
	value, _ := e.Get(name)
	return value + rest, nil
}

// isWordByte is PCRE's \w without the u modifier.
func isWordByte(c byte) bool {
	return c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isWindows() bool {
	return runtime.GOOS == "windows"
}

// trimSlashes is rtrim($path, '/\\').
func trimSlashes(path string) string {
	return strings.TrimRight(path, `/\`)
}
