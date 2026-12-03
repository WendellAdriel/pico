package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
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

// On a color terminal, the bump after an update draws under the update's one header and before its
// summary line.
func TestUpdateDrawsTheBumpUnderItsHeader(t *testing.T) {
	dir := installProject(t, map[string]any{"require": map[string]any{"acme/lib": ">=0.5"}}, "library")
	if err := os.Remove(filepath.Join(dir, "composer.lock")); err != nil {
		t.Fatal(err)
	}
	r := runApp(t, []string{"update", "--bump-after-update"}, inDir(dir), withTerminals(), withOneStream(), withEnv("TERM", "xterm-256color"))
	got := ansi.Strip(r.stdout)
	if r.code != 0 || strings.Count(got, "  pico  ") != 1 {
		t.Fatalf("code %d, want one header in:\n%s", r.code, got)
	}
	last := -1
	for _, want := range []string{"pico  update", "acme/app is a library", "Constraints", "1 constraint bumped", "1 installed"} {
		at := strings.Index(got, want)
		if at <= last {
			t.Fatalf("want %q after the previous part in:\n%s", want, got)
		}
		last = at
	}
}

// update -i starts with the updates a caret constraint allows checked: a 0.x minor bump breaks as a
// major one does.
func TestUpdateKindChecksOnlyCaretCompatibleUpdates(t *testing.T) {
	tests := []struct {
		from, to, kind string
		compatible     bool
	}{
		{"1.2.0.0", "1.4.1.0", "minor", true},
		{"2.0.3.0", "2.0.7.0", "patch", true},
		{"1.9.0.0", "2.1.0.0", "major", false},
		{"0.4.0.0", "0.5.0.0", "minor", false},
		{"0.4.0.0", "0.4.2.0", "patch", true},
		{"dev-main", "dev-main", "", false},
	}
	for _, test := range tests {
		if kind, compatible := updateKind(test.from, test.to); kind != test.kind || compatible != test.compatible {
			t.Errorf("updateKind(%s, %s) = %q, %v; want %q, %v", test.from, test.to, kind, compatible, test.kind, test.compatible)
		}
	}
}
