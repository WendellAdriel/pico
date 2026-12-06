package globalconfig

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const configJSON = `{
    "config": {
        "process-timeout": 600,
        "sort-packages": true,
        "preferred-install": {
            "acme/*": "source",
            "*": "dist"
        }
    },
    "repositories": {
        "acme": {
            "type": "vcs",
            "url": "https://github.com/acme/foo"
        }
    }
}
`

// Convert writes config.yaml with the settings at the top and repositories under its own key, and
// config.json read back from it holds the same data.
func TestConvertWritesConfigYAML(t *testing.T) {
	home, store := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(home, "config.json"), configJSON)
	created, err := Convert(home, store)
	if err != nil || len(created) != 1 || created[0].Name != FileName {
		t.Fatalf("created %v, %v", created, err)
	}
	yaml := created[0].Data
	want := header + "process-timeout: 600\nsort-packages: true\npreferred-install:\n  acme/*: source\n  \"*\": dist\n" +
		"repositories:\n  acme:\n    type: vcs\n    url: https://github.com/acme/foo\n"
	if string(yaml) != want || readFile(t, filepath.Join(home, FileName)) != want {
		t.Errorf("config.yaml:\n%s\nwant:\n%s", yaml, want)
	}
	if !sameJSON([]byte(configJSON), []byte(readFile(t, filepath.Join(home, "config.json")))) {
		t.Errorf("config.json changed its data:\n%s", readFile(t, filepath.Join(home, "config.json")))
	}
	if _, err := Convert(home, store); !errors.Is(err, ErrNothingToConvert) {
		t.Errorf("a second Convert: %v", err)
	}
}

// Without config.yaml, Sync leaves config.json alone, so a home shared with Composer changes only on request.
func TestSyncWithoutConfigYAMLChangesNothing(t *testing.T) {
	home := t.TempDir()
	writeFile(t, filepath.Join(home, "config.json"), `{"config": {"sort-packages": true}}`)
	if merged, err := Sync(home, t.TempDir()); err != nil || merged != nil {
		t.Fatalf("merged %v, %v", merged, err)
	}
	if got := readFile(t, filepath.Join(home, "config.json")); got != `{"config": {"sort-packages": true}}` {
		t.Errorf("config.json:\n%s", got)
	}
}

// An edit to config.yaml reaches config.json, and an outside change to config.json is merged back into
// config.yaml with its comments kept.
func TestSyncBothWays(t *testing.T) {
	home, store := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(home, "config.json"), configJSON)
	if _, err := Convert(home, store); err != nil {
		t.Fatal(err)
	}
	yamlPath, jsonPath := filepath.Join(home, FileName), filepath.Join(home, "config.json")
	writeFile(t, yamlPath, strings.Replace(readFile(t, yamlPath), "process-timeout: 600", "# CI is slow\nprocess-timeout: 900", 1))
	if merged, err := Sync(home, store); err != nil || len(merged) != 0 {
		t.Fatalf("merged %v, %v", merged, err)
	}
	if got := readFile(t, jsonPath); !strings.Contains(got, `"process-timeout": 900`) {
		t.Fatalf("config.json misses the edit:\n%s", got)
	}

	// Composer writes config.json as composer config -g does.
	writeFile(t, jsonPath, strings.Replace(strings.Replace(readFile(t, jsonPath), `"sort-packages": true`, `"sort-packages": false`, 1),
		`"process-timeout": 900,`, `"process-timeout": 900, "github-protocols": ["https"],`, 1))
	merged, err := Sync(home, store)
	if err != nil || !slices.Equal(merged, []string{"github-protocols", "sort-packages"}) {
		t.Fatalf("merged %v, %v", merged, err)
	}
	got := readFile(t, yamlPath)
	for _, want := range []string{"# CI is slow\nprocess-timeout: 900", "sort-packages: false", "github-protocols: [https]"} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in config.yaml:\n%s", want, got)
		}
	}
	if merged, err := Sync(home, store); err != nil || len(merged) != 0 {
		t.Errorf("a second Sync merged %v, %v", merged, err)
	}
}

// Without a record of what Pico wrote, as on a new store, config.yaml wins over config.json.
func TestSyncWithoutRecordKeepsConfigYAML(t *testing.T) {
	home := t.TempDir()
	writeFile(t, filepath.Join(home, "config.json"), configJSON)
	if _, err := Convert(home, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(home, "config.json"), `{"config": {"sort-packages": false}}`)
	if merged, err := Sync(home, t.TempDir()); err != nil || len(merged) != 0 {
		t.Fatalf("merged %v, %v", merged, err)
	}
	if got := readFile(t, filepath.Join(home, "config.json")); !strings.Contains(got, `"sort-packages": true`) {
		t.Errorf("config.json:\n%s", got)
	}
}

func TestToYAMLRejectsWhatItCannotHold(t *testing.T) {
	for _, data := range []string{`{"name": "acme/global"}`, `[]`, `{"config": {"repositories": {}}}`} {
		if _, err := ToYAML([]byte(data)); err == nil {
			t.Errorf("%s converted", data)
		}
	}
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- a test file.
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
