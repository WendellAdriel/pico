// Package picoconfig reads and writes pico.config.yaml, the settings only Pico reads.
package picoconfig

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"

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
	// PHP is the PHP version the project runs, such as 8.4, and PHPSet the StaticPHP extension set.
	PHP, PHPSet string
}

// phpVersion is a PHP version a project can pin: a major, a minor line or a patch.
var phpVersion = regexp.MustCompile(`^\d+(\.\d+){0,2}$`)

// IsPHPVersion reports whether version is one a project can pin, such as 8, 8.4 or 8.4.28.
func IsPHPVersion(version string) bool { return phpVersion.MatchString(version) }

// Load reads dir/pico.config.yaml. A missing file is an empty config; an unknown key is an error, so a
// typo does not silently change nothing.
func Load(dir string) (Config, error) {
	data, err := os.ReadFile(filepath.Join(dir, FileName)) // #nosec G304 -- the project's own settings file.
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, err
	}
	return parse(data)
}

// parse reads the contents of pico.config.yaml.
func parse(data []byte) (Config, error) {
	var config Config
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
		case "php":
			// The literal text, since YAML reads an unquoted 8.10 as the number 8.1.
			if value.Kind != yaml.ScalarNode || !phpVersion.MatchString(value.Value) {
				return config, yamlfile.Errorf(FileName, value, "php must be a PHP version, such as 8.4")
			}
			config.PHP = value.Value
		case "php-set":
			if config.PHPSet, err = yamlfile.String(FileName, "php-set", value); err != nil {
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

# The PHP this project runs, from the builds Pico installs. Set it with pico php pin.
# php: "8.4"
# php-set: common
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

// SetPHP writes php and php-set to dir/pico.config.yaml; an empty set removes php-set, and an empty
// version removes both. It replaces the lines in place and keeps every other line, comments included.
func SetPHP(dir, version, set string) error {
	path := filepath.Join(dir, FileName)
	contents, err := os.ReadFile(path) // #nosec G304 -- the project's own settings file.
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	values := map[string]string{"php": `"` + version + `"`}
	if set != "" {
		values["php-set"] = set
	}
	var text strings.Builder
	for _, line := range strings.SplitAfter(string(contents), "\n") {
		key, _, found := strings.Cut(line, ":")
		switch {
		case found && (version == "" || set == "") && key == "php-set", found && version == "" && key == "php":
		case found && values[key] != "":
			text.WriteString(key + ": " + values[key] + "\n")
			delete(values, key)
		default:
			text.WriteString(line)
		}
	}
	if version != "" {
		for _, key := range []string{"php", "php-set"} {
			if value, missing := values[key]; missing {
				if text.Len() > 0 && !strings.HasSuffix(text.String(), "\n") {
					text.WriteString("\n")
				}
				text.WriteString(key + ": " + value + "\n")
			}
		}
	}
	// The lines are edited as text, so a layout this does not follow, such as an indented key or a
	// value on the next line, must not leave a file that loads differently.
	if config, err := parse([]byte(text.String())); err != nil || config.PHP != version || config.PHPSet != set {
		return fmt.Errorf("Pico could not update php in %s; edit it by hand", path)
	}
	return fsutil.SafeFilePutContents(path, []byte(text.String()), 0o666)
}
