// Package picoconfig reads and writes pico.config.yaml, the settings only Pico reads.
package picoconfig

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/yamlfile"
)

// FileName is the file that holds settings only Pico reads. Anything Composer defines stays in the manifest,
// so the two tools never disagree about it.
const FileName = "pico.config.yaml"

// Config is pico.config.yaml.
type Config struct {
	// ComposerLock says whether Pico also writes composer.lock. Pico records it the first time it writes
	// pico.lock: true when the project already had a composer.lock, false otherwise.
	ComposerLock *bool
	// Workspace lists the projects that share the store, as globs relative to the file.
	Workspace []string
}

// Load reads dir/pico.config.yaml. A missing file is an empty config; an unknown key is an error, so a
// typo does not silently change nothing.
func Load(dir string) (Config, error) {
	var config Config
	data, err := os.ReadFile(filepath.Join(dir, FileName)) // #nosec G304 -- the project's own settings file.
	if errors.Is(err, fs.ErrNotExist) {
		return config, nil
	}
	if err != nil {
		return config, err
	}
	root, err := yamlfile.Parse(FileName, data)
	if err != nil || root == nil {
		return config, err
	}
	pairs, err := yamlfile.Mapping(FileName, "the file", root)
	if err != nil {
		return config, err
	}
	for _, pair := range pairs {
		key, value := pair[0], pair[1]
		switch key.Value {
		case "composer-lock":
			enabled, err := yamlfile.Bool(FileName, "composer-lock", value)
			if err != nil {
				return config, err
			}
			config.ComposerLock = &enabled
		case "workspace":
			if config.Workspace, err = yamlfile.Strings(FileName, "workspace", value); err != nil {
				return config, err
			}
		default:
			return config, yamlfile.Errorf(FileName, key, "unknown setting %q", key.Value)
		}
	}
	return config, nil
}

// template is the file Pico creates: the decided composer-lock value, then every other setting commented
// out with its default.
const template = `# Pico settings. Composer settings go in pico.yaml or composer.json.

# Also write composer.lock, so Composer and other tools can read it.
composer-lock: %t

# Projects that share the store and run together. Globs relative to this file.
# workspace: []
`

// RecordComposerLock writes composer-lock to dir/pico.config.yaml unless it is already set, creating the
// file from the template when it does not exist.
func RecordComposerLock(dir string, enabled bool) error {
	config, err := Load(dir)
	if err != nil || config.ComposerLock != nil {
		return err
	}
	path := filepath.Join(dir, FileName)
	contents, err := os.ReadFile(path) // #nosec G304 -- the project's own settings file.
	switch {
	case errors.Is(err, fs.ErrNotExist):
		contents = fmt.Appendf(nil, template, enabled)
	case err != nil:
		return err
	default:
		if len(contents) > 0 && contents[len(contents)-1] != '\n' {
			contents = append(contents, '\n')
		}
		contents = append(contents, "composer-lock: "+strconv.FormatBool(enabled)+"\n"...)
	}
	return fsutil.SafeFilePutContents(path, contents, 0o666)
}
