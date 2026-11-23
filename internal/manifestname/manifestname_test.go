package manifestname

import (
	"path/filepath"
	"testing"
)

func TestSelect(t *testing.T) {
	cases := []struct {
		composer string
		picoYAML bool
		want     Pair
	}{
		{"", false, Pair{JSON: "./composer.json"}},
		{"", true, Pair{YAML: "pico.yaml", JSON: "./composer.json"}},
		{"api.yaml", true, Pair{YAML: "api.yaml", JSON: "api.json"}},
		{"sub/api.yml", false, Pair{YAML: "sub/api.yml", JSON: "sub/api.json"}},
		{"composer.json", true, Pair{JSON: "composer.json"}},
		{"api.json", true, Pair{JSON: "api.json"}},
	}
	for _, c := range cases {
		got := Select(c.composer, func(path string) bool { return c.picoYAML && path == DefaultYAML })
		if got != c.want {
			t.Errorf("Select(%q, pico.yaml %v) = %+v, want %+v", c.composer, c.picoYAML, got, c.want)
		}
		if json := JSON(c.composer); json != c.want.JSON {
			t.Errorf("JSON(%q) = %q, want %q", c.composer, json, c.want.JSON)
		}
	}
}

// Source agrees with Select: an x.yaml beside x.json is the manifest only when COMPOSER names it.
func TestSourceAgreesWithSelect(t *testing.T) {
	dir := filepath.Join("app", "sub")
	present := map[string]bool{filepath.Join(dir, "pico.yaml"): true, filepath.Join(dir, "api.yaml"): true}
	exists := func(path string) bool { return present[path] }
	cases := []struct{ composer, file, want string }{
		{"", filepath.Join(dir, "composer.json"), filepath.Join(dir, "pico.yaml")},
		{"api.yaml", filepath.Join(dir, "api.json"), filepath.Join(dir, "api.yaml")},
		{"other/api.yaml", filepath.Join(dir, "api.json"), filepath.Join(dir, "api.yaml")},
		{"api.yml", filepath.Join(dir, "api.json"), ""},
		{"api.json", filepath.Join(dir, "api.json"), ""},
		{"composer.json", filepath.Join(dir, "composer.json"), ""},
		{"", filepath.Join("elsewhere", "composer.json"), ""},
	}
	for _, c := range cases {
		if got := Source(c.composer, c.file, exists); got != c.want {
			t.Errorf("Source(%q, %q) = %q, want %q", c.composer, c.file, got, c.want)
		}
	}
}

func TestForInit(t *testing.T) {
	cases := map[string]Pair{
		"":          {YAML: "./pico.yaml", JSON: "./composer.json"},
		"api.yaml":  {YAML: "api.yaml", JSON: "api.json"},
		"api.json":  {YAML: "api.yaml", JSON: "api.json"},
		"manifest":  {YAML: "manifest.yaml", JSON: "manifest"},
		"a/api.yml": {YAML: "a/api.yml", JSON: "a/api.json"},
	}
	for composer, want := range cases {
		if got := ForInit(composer); got != want {
			t.Errorf("ForInit(%q) = %+v, want %+v", composer, got, want)
		}
	}
}

func TestTrim(t *testing.T) {
	if got := Trim(" \tapi.yaml\n\x00\x0B"); got != "api.yaml" {
		t.Errorf("Trim = %q", got)
	}
}
