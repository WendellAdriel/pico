// Package globalconfig keeps COMPOSER_HOME's config.yaml, the YAML form of config.json that config --global
// --convert creates, writing config.json from it and merging back edits made to config.json.
package globalconfig

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/manifest"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/yamlfile"
)

// FileName is the global settings file beside config.json.
const FileName = "config.yaml"

// header starts every config.yaml Pico creates.
const header = "# Global settings. Pico writes config.json from this file.\n"

// ErrExists is returned by Convert when config.yaml already exists.
var ErrExists = errors.New(FileName + " already exists")

// ToYAML converts config.json to config.yaml: the settings under config become top-level keys, and
// repositories stays a key of its own.
func ToYAML(configJSON []byte) ([]byte, error) {
	root, err := phpjson.Parse(configJSON)
	if err != nil {
		return nil, fmt.Errorf("config.json: %w", err)
	}
	if root.Kind != '{' {
		return nil, errors.New("config.json must hold a JSON object")
	}
	var b strings.Builder
	b.WriteString(header)
	var repositories *phpjson.Value
	for i, key := range root.Keys {
		switch key {
		case "config":
			settings := root.Values[i]
			if settings.Kind != '{' {
				return nil, errors.New("config.json: config must be an object")
			}
			for j, name := range settings.Keys {
				if name == "repositories" {
					return nil, errors.New("config.json: config.repositories is not a setting config.yaml can hold")
				}
				yamlfile.WriteEntry(&b, "", name, settings.Values[j])
			}
		case "repositories":
			repositories = &root.Values[i]
		default:
			return nil, fmt.Errorf("config.json has a top-level %q key, which config.yaml cannot hold", key)
		}
	}
	if repositories != nil {
		yamlfile.WriteEntry(&b, "", "repositories", *repositories)
	}
	yaml := []byte(b.String())
	back, err := ToJSON(yaml)
	if err != nil {
		return nil, fmt.Errorf("config.json cannot be written as config.yaml: %w", err)
	}
	if !sameJSON(configJSON, back) {
		return nil, errors.New("config.json cannot be written as config.yaml: converting back gives different data")
	}
	return yaml, nil
}

// ToJSON converts config.yaml to the config.json Composer reads.
func ToJSON(configYAML []byte) ([]byte, error) {
	root, err := yamlfile.Parse(FileName, configYAML)
	if err != nil {
		return nil, err
	}
	data := phpjson.Value{Kind: '{'}
	if root != nil {
		if data, err = manifest.Value(FileName, root); err != nil {
			return nil, err
		}
		if data.Kind != '{' {
			return nil, yamlfile.Errorf(FileName, root, "the file must be a mapping")
		}
	}
	settings := phpjson.Value{Kind: '{'}
	out := phpjson.Value{Kind: '{'}
	var repositories *phpjson.Value
	for i, key := range data.Keys {
		if key == "repositories" {
			repositories = &data.Values[i]
			continue
		}
		settings.Keys, settings.Values = append(settings.Keys, key), append(settings.Values, data.Values[i])
	}
	out.Keys, out.Values = []string{"config"}, []phpjson.Value{settings}
	if repositories != nil {
		out.Keys, out.Values = append(out.Keys, "repositories"), append(out.Values, *repositories)
	}
	return append(phpjson.EncodePretty(out), '\n'), nil
}

// Convert writes home's config.yaml from its config.json, or from an empty config when there is none, and
// returns what it wrote. recordDir keeps the hash of the config.json Pico writes, under data-dir.
func Convert(home, recordDir string) ([]byte, error) {
	yamlPath, jsonPath := filepath.Join(home, FileName), filepath.Join(home, "config.json")
	if fsutil.Exists(yamlPath) {
		return nil, ErrExists
	}
	data, err := os.ReadFile(jsonPath) // #nosec G304 -- the global config.json.
	if errors.Is(err, fs.ErrNotExist) {
		data, err = []byte("{}"), nil
	}
	if err != nil {
		return nil, err
	}
	yaml, err := ToYAML(data)
	if err != nil {
		return nil, err
	}
	if err := fsutil.SafeFilePutContents(yamlPath, yaml, 0o600); err != nil {
		return nil, err
	}
	return yaml, writeJSON(jsonPath, yaml, recordDir)
}

// Sync writes config.json from config.yaml, first merging in, and returning, settings changed in a
// config.json Pico didn't write last. Without a record in recordDir, config.yaml wins.
func Sync(home, recordDir string) (merged []string, err error) {
	yamlPath, jsonPath := filepath.Join(home, FileName), filepath.Join(home, "config.json")
	yaml, err := os.ReadFile(yamlPath) // #nosec G304 -- the global config.yaml.
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	generated, err := ToJSON(yaml)
	if err != nil {
		return nil, err
	}
	current, err := os.ReadFile(jsonPath) // #nosec G304 -- the global config.json.
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil && !sameJSON(current, generated) {
		if last, recorded := manifest.GeneratedLast(recordDir, jsonPath, current); recorded && !last {
			if merged, yaml, err = mergeBack(yaml, current); err != nil {
				return nil, err
			}
			if err := fsutil.SafeFilePutContents(yamlPath, yaml, 0o600); err != nil {
				return nil, err
			}
		}
	}
	return merged, writeJSON(jsonPath, yaml, recordDir)
}

// mergeBack carries configJSON into configYAML and names the settings that changed.
func mergeBack(configYAML, configJSON []byte) ([]string, []byte, error) {
	fresh, err := ToYAML(configJSON)
	if err != nil {
		return nil, nil, err
	}
	out := fresh
	if merged, ok := manifest.Merge(configYAML, fresh); ok {
		if back, err := ToJSON(merged); err == nil && sameJSON(configJSON, back) {
			out = merged
		}
	}
	return changedKeys(configYAML, out), out, nil
}

// changedKeys are the top-level keys of config.yaml whose value differs between before and after.
func changedKeys(before, after []byte) []string {
	read := func(data []byte) phpjson.Value {
		root, err := yamlfile.Parse(FileName, data)
		if err != nil || root == nil {
			return phpjson.Value{Kind: '{'}
		}
		v, _ := manifest.Value(FileName, root)
		return v
	}
	a, b := read(before), read(after)
	var keys []string
	for _, side := range [][2]phpjson.Value{{a, b}, {b, a}} {
		for i, key := range side[0].Keys {
			j := slices.Index(side[1].Keys, key)
			if (j < 0 || !manifest.SameData(side[0].Values[i], side[1].Values[j])) && !slices.Contains(keys, key) {
				keys = append(keys, key)
			}
		}
	}
	slices.Sort(keys)
	return keys
}

// writeJSON writes config.json from configYAML when it differs, and records what Pico wrote.
func writeJSON(jsonPath string, configYAML []byte, recordDir string) error {
	generated, err := ToJSON(configYAML)
	if err != nil {
		return err
	}
	if current, err := os.ReadFile(jsonPath); err != nil || string(current) != string(generated) { // #nosec G304 -- the global config.json.
		if err := fsutil.SafeFilePutContents(jsonPath, generated, 0o600); err != nil {
			return err
		}
	}
	manifest.RecordGenerated(recordDir, jsonPath, generated)
	return nil
}

// sameJSON reports whether two JSON files hold the same data, whatever their key order and formatting.
func sameJSON(a, b []byte) bool {
	va, errA := phpjson.Parse(a)
	vb, errB := phpjson.Parse(b)
	return errA == nil && errB == nil && manifest.SameData(va, vb)
}
