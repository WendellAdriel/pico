// Package manifestname pairs a project's YAML and JSON manifest names (decision 0015, kickoff decision 3).
// Every package that needs to know which file is the manifest asks here.
package manifestname

import (
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

const (
	// DefaultYAML is the YAML manifest Pico picks up on its own, without COMPOSER.
	DefaultYAML = "pico.yaml"
	// DefaultJSON is Composer's manifest without COMPOSER.
	DefaultJSON = "./composer.json"
	// PicoLock is Pico's lock file, beside the manifest.
	PicoLock = "pico.lock"
)

// Pair is a project's manifests. YAML is empty when the JSON file is the manifest.
type Pair struct {
	YAML, JSON string
}

// Trim is COMPOSER as Composer reads it, with PHP's default trim set removed.
func Trim(composer string) string {
	return strings.Trim(composer, phpjson.TrimSet)
}

// Select picks the manifest from a trimmed COMPOSER: x.yaml or x.yml with x.json, any other value as JSON,
// and without COMPOSER pico.yaml when it exists.
func Select(composer string, exists func(string) bool) Pair {
	if composer == "" {
		if exists(DefaultYAML) {
			return Pair{YAML: DefaultYAML, JSON: DefaultJSON}
		}
		return Pair{JSON: DefaultJSON}
	}
	if json, ok := jsonBeside(composer); ok {
		return Pair{YAML: composer, JSON: json}
	}
	return Pair{JSON: composer}
}

// JSON is the file Composer and Pico read for a trimmed COMPOSER value: the .json beside a YAML manifest,
// the value itself, or ./composer.json.
func JSON(composer string) string {
	if composer == "" {
		return DefaultJSON
	}
	if json, ok := jsonBeside(composer); ok {
		return json
	}
	return composer
}

// Source is the YAML manifest composerFile is generated from under a trimmed COMPOSER, or "". It is looked
// up beside composerFile, so it follows a switch to a parent directory.
func Source(composer, composerFile string, exists func(string) bool) string {
	name := DefaultYAML
	if composer != "" {
		if _, ok := jsonBeside(composer); !ok {
			return ""
		}
		name = filepath.Base(composer)
	}
	yaml := filepath.Join(filepath.Dir(composerFile), name)
	if !exists(yaml) {
		return ""
	}
	return yaml
}

// ForInit names the files pico init writes for a trimmed COMPOSER value: pico.yaml and composer.json,
// the YAML manifest COMPOSER names and its .json, or x.yaml for a COMPOSER of x.json.
func ForInit(composer string) Pair {
	if composer == "" {
		return Pair{YAML: "./" + DefaultYAML, JSON: DefaultJSON}
	}
	if json, ok := jsonBeside(composer); ok {
		return Pair{YAML: composer, JSON: json}
	}
	return Pair{YAML: strings.TrimSuffix(composer, ".json") + ".yaml", JSON: composer}
}

// jsonBeside is the .json file a YAML manifest name generates, and whether name is a YAML manifest.
func jsonBeside(name string) (string, bool) {
	for _, ext := range []string{".yaml", ".yml"} {
		if base, ok := strings.CutSuffix(name, ext); ok {
			return base + ".json", true
		}
	}
	return "", false
}
