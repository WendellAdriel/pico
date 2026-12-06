// Package globalconfig keeps COMPOSER_HOME's config.yaml and auth.yaml, the YAML forms of config.json and
// auth.json that config --global --convert creates, writing the JSON files from them and merging back
// edits made to the JSON files.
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

// ErrNothingToConvert is returned by Convert when config.yaml exists, and auth.yaml exists or auth.json
// does not.
var ErrNothingToConvert = errors.New("nothing to convert")

// JSONError is returned when config.json or auth.json holds something the YAML file cannot hold: by
// Convert, which leaves that JSON file as the source, and by Sync and SyncAuth for a change made outside
// Pico, which leaves both files as they are.
type JSONError struct {
	File string
	Err  error
}

func (e *JSONError) Error() string { return e.Err.Error() }

func (e *JSONError) Unwrap() error { return e.Err }

// pair is a YAML file Pico keeps in COMPOSER_HOME and the JSON file it writes from it.
type pair struct {
	yaml, json     string
	toJSON, toYAML func([]byte) ([]byte, error)
	same           func(a, b []byte) bool
	// private keeps the JSON file readable by its owner only.
	private bool
	// unrecorded, when set, is what to merge back from a JSON file Pico has no record of, given the file
	// generated from the YAML file. Without it the YAML file wins.
	unrecorded func(generated, current []byte) []byte
}

var (
	configPair = pair{yaml: FileName, json: "config.json", toJSON: ToJSON, toYAML: ToYAML, same: sameJSON}
	authPair   = pair{yaml: AuthFileName, json: "auth.json", toJSON: AuthToJSON, toYAML: AuthToYAML, same: sameAuth,
		private: true, unrecorded: authWithJSONOnly}
)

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

// Created is a YAML file Convert wrote.
type Created struct {
	Name string
	Data []byte
}

// Convert writes home's config.yaml from its config.json, or from an empty config when there is none, and
// its auth.yaml from its auth.json, each only when it is missing, and returns what it wrote. A JSON file
// that cannot be converted stays the source: Convert still writes the other file, and returns a
// *JSONError beside it. recordDir keeps the hash of the JSON files Pico writes, under data-dir.
func Convert(home, recordDir string) ([]Created, error) {
	var created []Created
	var failed error
	found := false
	for _, p := range []pair{configPair, authPair} {
		if fsutil.Exists(filepath.Join(home, p.yaml)) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(home, p.json)) // #nosec G304 -- a global settings file.
		switch {
		case errors.Is(err, fs.ErrNotExist) && p.yaml == FileName:
			data = []byte(`{"config": {}}`) // What Composer creates.
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return created, err
		}
		found = true
		yaml, err := p.toYAML(data)
		if err != nil {
			failed = &JSONError{File: p.json, Err: err}
			continue
		}
		if err := fsutil.SafeFilePutContents(filepath.Join(home, p.yaml), yaml, 0o600); err != nil {
			return created, err
		}
		if err := p.writeJSON(home, yaml, recordDir); err != nil {
			return created, err
		}
		created = append(created, Created{p.yaml, yaml})
	}
	if !found {
		return nil, ErrNothingToConvert
	}
	return created, failed
}

// Sync writes config.json from config.yaml, first merging in, and returning, settings changed in a
// config.json Pico didn't write last. Without a record in recordDir, config.yaml wins. A change that
// config.yaml cannot hold is a *JSONError, and both files stay as they are.
func Sync(home, recordDir string) (merged []string, err error) {
	return configPair.sync(home, recordDir)
}

// SyncAuth is Sync for auth.yaml and auth.json; it returns the hosts whose credentials it merged. Without
// a record, auth.yaml wins for the hosts it has, and the hosts only auth.json has are merged in.
func SyncAuth(home, recordDir string) (hosts []string, err error) {
	return authPair.sync(home, recordDir)
}

func (p pair) sync(home, recordDir string) (merged []string, err error) {
	yamlPath, jsonPath := filepath.Join(home, p.yaml), filepath.Join(home, p.json)
	yaml, err := os.ReadFile(yamlPath) // #nosec G304 -- a global settings file.
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	generated, err := p.toJSON(yaml)
	if err != nil {
		return nil, err
	}
	current, err := os.ReadFile(jsonPath) // #nosec G304 -- a global settings file.
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil && !p.same(current, generated) {
		last, recorded := manifest.GeneratedLast(recordDir, jsonPath, current)
		outside := current
		if !recorded && p.unrecorded != nil {
			outside, recorded = p.unrecorded(generated, current), true
		}
		if recorded && !last && !p.same(outside, generated) {
			if merged, yaml, err = p.mergeBack(yaml, outside); err != nil {
				return nil, &JSONError{File: p.json, Err: err}
			}
			if err := fsutil.SafeFilePutContents(yamlPath, yaml, 0o600); err != nil {
				return nil, err
			}
		}
	}
	return merged, p.writeJSON(home, yaml, recordDir)
}

// mergeBack carries the JSON file into the YAML file and names the top-level keys that changed.
func (p pair) mergeBack(configYAML, configJSON []byte) ([]string, []byte, error) {
	fresh, err := p.toYAML(configJSON)
	if err != nil {
		return nil, nil, err
	}
	out := fresh
	if merged, ok := manifest.Merge(configYAML, fresh); ok {
		if back, err := p.toJSON(merged); err == nil && p.same(configJSON, back) {
			out = merged
		}
	}
	return changedKeys(configYAML, out), out, nil
}

// changedKeys are the top-level keys, settings or hosts, whose value differs between before and after.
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

// writeJSON writes the JSON file from the YAML file when it differs, and records what Pico wrote. A
// private file is readable by its owner only, whoever loosened its mode.
func (p pair) writeJSON(home string, data []byte, recordDir string) error {
	jsonPath := filepath.Join(home, p.json)
	generated, err := p.toJSON(data)
	if err != nil {
		return err
	}
	if current, err := os.ReadFile(jsonPath); err != nil || string(current) != string(generated) { // #nosec G304 -- a global settings file.
		if err := fsutil.SafeFilePutContents(jsonPath, generated, 0o600); err != nil {
			return err
		}
	}
	// A replaced file keeps its mode, which may let others read the credentials.
	if info, err := os.Stat(jsonPath); p.private && err == nil && info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(jsonPath, 0o600); err != nil {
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
