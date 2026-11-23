package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The cases of Composer's VersionParserTest::provideParseNameVersionPairsData, plus the separators.
func TestParseNameVersionPairs(t *testing.T) {
	tests := []struct {
		pairs []string
		want  []nameVersion
	}{
		{[]string{"php:^7.0"}, []nameVersion{{"php", "^7.0", true}}},
		{[]string{"php", "^7.0"}, []nameVersion{{"php", "^7.0", true}}},
		{[]string{"php", "ext-apcu"}, []nameVersion{{name: "php"}, {name: "ext-apcu"}}},
		{[]string{"foo/*", "bar*", "acme/baz", "*@dev"}, []nameVersion{{name: "foo/*"}, {name: "bar*"}, {"acme/baz", "*@dev", true}}},
		{[]string{"php", "*"}, []nameVersion{{"php", "*", true}}},
		{[]string{" acme/lib=1.0 ", "acme/dep 2.0 || 3.0"}, []nameVersion{{"acme/lib", "1.0", true}, {"acme/dep", "2.0 || 3.0", true}}},
	}
	for _, test := range tests {
		if got := parseNameVersionPairs(test.pairs); !reflect.DeepEqual(got, test.want) {
			t.Errorf("%q gave %+v, want %+v", test.pairs, got, test.want)
		}
	}
}

// Scripts and plugins stop an update before the lock changes, until Pico can run them (Phase 9 kickoff
// decision 4). A plugin is found in the new solution, also when an install without a lock resolves one.
func TestUpdateRejectsScriptsAndPlugins(t *testing.T) {
	scripts := map[string]any{"scripts": map[string]any{"post-update-cmd": "echo hi"}}
	tests := []struct {
		name     string
		manifest map[string]any
		libType  string
		args     []string
		message  string
	}{
		{"scripts", scripts, "library", []string{"update"}, "This project defines post-update-cmd scripts"},
		{"no scripts", scripts, "library", []string{"update", "--no-scripts"}, ""},
		{"plugin", nil, "composer-plugin", []string{"update"}, "This project installs the plugins acme/lib"},
		{"plugin without a lock", nil, "composer-plugin", []string{"install"}, "This project installs the plugins acme/lib"},
		{"no plugins", nil, "composer-plugin", []string{"update", "--no-plugins"}, ""},
		{"plugin not installed", nil, "composer-plugin", []string{"update", "--no-install"}, ""},
		{"disabled plugin", map[string]any{"config": map[string]any{"allow-plugins": map[string]any{"acme/*": false}}}, "composer-plugin", []string{"update"}, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := installProject(t, test.manifest, test.libType)
			if test.name == "plugin without a lock" {
				if err := os.Remove(filepath.Join(dir, "composer.lock")); err != nil {
					t.Fatal(err)
				}
			}
			before, _ := os.ReadFile(filepath.Join(dir, "composer.lock"))
			r := runApp(t, test.args, inDir(dir))
			if test.message == "" {
				if r.code != 0 {
					t.Fatalf("code %d\n%s", r.code, r.stderr)
				}
				return
			}
			if r.code != 1 || !strings.Contains(oneLine(r.stderr), test.message) {
				t.Fatalf("code %d\n%s", r.code, r.stderr)
			}
			for _, path := range []string{"vendor", "pico.lock"} {
				if _, err := os.Stat(filepath.Join(dir, path)); err == nil {
					t.Errorf("%s was written", path)
				}
			}
			if after, _ := os.ReadFile(filepath.Join(dir, "composer.lock")); string(after) != string(before) {
				t.Error("composer.lock changed")
			}
		})
	}
}

// Pico cannot audit yet, so an update says it skipped the audit unless --no-audit or COMPOSER_NO_AUDIT
// asks for none (Phase 9 update decision).
func TestUpdateWarnsThatItDidNotAudit(t *testing.T) {
	const warning = "Pico cannot audit packages yet"
	tests := []struct {
		name string
		args []string
		env  map[string]string
		want bool
	}{
		{"default", nil, nil, true},
		{"no audit", []string{"--no-audit"}, nil, false},
		{"environment", nil, map[string]string{"COMPOSER_NO_AUDIT": "1"}, false},
		{"no install", []string{"--no-install"}, nil, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := installProject(t, nil, "library")
			options := []runOption{inDir(dir)}
			for name, value := range test.env {
				options = append(options, withEnv(name, value))
			}
			r := runApp(t, append([]string{"update"}, test.args...), options...)
			if r.code != 0 {
				t.Fatalf("code %d\n%s", r.code, r.stderr)
			}
			if got := strings.Contains(oneLine(r.stderr), warning); got != test.want {
				t.Errorf("warned %v, want %v\n%s", got, test.want, r.stderr)
			}
		})
	}
}

// Options Pico cannot carry out yet fail before any change instead of being ignored.
func TestUpdateRejectsWhatItCannotDoYet(t *testing.T) {
	tests := []struct {
		name     string
		manifest map[string]any
		args     []string
		message  string
	}{
		{"interactive", nil, []string{"-i"}, "Pico cannot select packages interactively yet"},
		{"bump option", nil, []string{"--bump-after-update"}, "Pico cannot bump requirements yet"},
		{"bump setting", map[string]any{"config": map[string]any{"bump-after-update": true}}, nil, "Pico cannot bump requirements yet"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := installProject(t, test.manifest, "library")
			r := runApp(t, append([]string{"update"}, test.args...), inDir(dir))
			if r.code != 1 || !strings.Contains(oneLine(r.stderr), test.message) {
				t.Fatalf("code %d\n%s", r.code, r.stderr)
			}
			if _, err := os.Stat(filepath.Join(dir, "pico.lock")); err == nil {
				t.Error("pico.lock was written")
			}
		})
	}
}

// A new project's first update writes pico.lock only, and records that choice in pico.config.yaml (decision 0002).
func TestUpdateOfANewProjectWritesPicoLockOnly(t *testing.T) {
	dir := installProject(t, nil, "library")
	if err := os.Remove(filepath.Join(dir, "composer.lock")); err != nil {
		t.Fatal(err)
	}
	if r := runApp(t, []string{"update"}, inDir(dir)); r.code != 0 {
		t.Fatalf("code %d\n%s", r.code, r.stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "composer.lock")); err == nil {
		t.Error("composer.lock was written")
	}
	if picoLock := string(readTestFile(t, filepath.Join(dir, "pico.lock"))); !strings.Contains(picoLock, "\n  acme/lib:\n") {
		t.Errorf("pico.lock does not lock acme/lib:\n%s", picoLock)
	}
	if settings := string(readTestFile(t, filepath.Join(dir, "pico.config.yaml"))); !strings.Contains(settings, "\ncomposer-lock: false\n") {
		t.Errorf("pico.config.yaml does not record composer-lock off:\n%s", settings)
	}
	if _, err := os.Stat(filepath.Join(dir, "vendor", "acme", "lib", "src", "Thing.php")); err != nil {
		t.Error(err)
	}
}
