package phpinstall

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/yamlfile"
)

// Choice is a PHP version line and set, as the global file and pico.config.yaml name them.
type Choice struct {
	Line, Set string
}

// GlobalFile is where `pico php use` records the global choice.
func (m *Manager) GlobalFile() string { return filepath.Join(m.Dir, "global.yaml") }

// Global reads the global choice. ok is false when none is set.
func (m *Manager) Global() (choice Choice, ok bool, err error) {
	file := m.GlobalFile()
	data, err := os.ReadFile(file) // #nosec G304 -- Pico's own file.
	if os.IsNotExist(err) {
		return Choice{}, false, nil
	}
	if err != nil {
		return Choice{}, false, err
	}
	root, err := yamlfile.Parse(file, data)
	if err != nil || root == nil {
		return Choice{}, false, err
	}
	pairs, err := yamlfile.Mapping(file, "the file", root)
	if err != nil {
		return Choice{}, false, err
	}
	for _, pair := range pairs {
		value, err := yamlfile.String(file, pair[0].Value, pair[1])
		if err != nil {
			return Choice{}, false, err
		}
		switch pair[0].Value {
		case "version":
			choice.Line = value
		case "set":
			choice.Set = value
		default:
			return Choice{}, false, yamlfile.Errorf(file, pair[0], "unknown setting %s", pair[0].Value)
		}
	}
	if choice.Line == "" {
		return Choice{}, false, yamlfile.Errorf(file, root, "version is missing")
	}
	if choice.Set == "" {
		choice.Set = Sets[0]
	}
	if !slices.Contains(Sets, choice.Set) {
		return Choice{}, false, yamlfile.Errorf(file, root, "set must be one of %s", strings.Join(Sets, ", "))
	}
	return choice, true, nil
}

// SetGlobal records the global choice.
func (m *Manager) SetGlobal(c Choice) error {
	if err := os.MkdirAll(m.Dir, 0o755); err != nil {
		return err
	}
	content := "# The PHP Pico runs outside projects that pin one. Change it with `pico php use`.\n" +
		"version: \"" + c.Line + "\"\nset: " + c.Set + "\n"
	return fsutil.SafeFilePutContents(m.GlobalFile(), []byte(content), 0o644)
}

// ClearGlobal goes back to the PHP on PATH.
func (m *Manager) ClearGlobal() error {
	if err := os.Remove(m.GlobalFile()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Find is the installed build of a choice, if any.
func (m *Manager) Find(c Choice) (Installed, bool, error) {
	builds, err := m.Installed()
	if err != nil {
		return Installed{}, false, err
	}
	for _, b := range builds {
		if b.Line == c.Line && b.Set == c.Set {
			return b, true, nil
		}
	}
	return Installed{}, false, nil
}
