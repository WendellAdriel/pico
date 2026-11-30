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

// A plugin allow-plugins doesn't list stops a noninteractive update when it is about to be installed, as
// PluginInstaller::prepare does, also when an install without a lock resolves one. --no-plugins, --no-install
// and a rule that disables the plugin let the update go on.
func TestUpdateBlocksUntrustedPlugins(t *testing.T) {
	tests := []struct {
		name     string
		manifest map[string]any
		libType  string
		args     []string
		message  string
	}{
		{"plugin", nil, "composer-plugin", []string{"update"}, "acme/lib contains a Composer plugin which is blocked by your allow-plugins config"},
		{"plugin without a lock", nil, "composer-plugin", []string{"install"}, "acme/lib contains a Composer plugin which is blocked by your allow-plugins config"},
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
		})
	}
}

// An update audits what it leaves, the lock with --no-install, unless --no-audit or COMPOSER_NO_AUDIT
// asks for none.
func TestUpdateAudits(t *testing.T) {
	const found = "No security vulnerability advisories found."
	tests := []struct {
		name string
		args []string
		env  map[string]string
		want bool
	}{
		{"default", nil, nil, true},
		{"no audit", []string{"--no-audit"}, nil, false},
		{"environment", nil, map[string]string{"COMPOSER_NO_AUDIT": "1"}, false},
		{"no install", []string{"--no-install"}, nil, true},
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
			if got := strings.Contains(r.stdout, found); got != test.want {
				t.Errorf("audited %v, want %v\n%s", got, test.want, r.stdout)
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
