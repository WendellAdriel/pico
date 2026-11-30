package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A package missing from vendor/ is reported, the autoloader is still written, and the exit code is 1.
func TestDumpAutoloadReportsMissingPackages(t *testing.T) {
	dir := installProject(t, nil, "library")
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	if err := os.RemoveAll(filepath.Join(dir, "vendor", "acme", "lib")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "vendor", "composer", "autoload_static.php")); err != nil {
		t.Fatal(err)
	}
	r := runApp(t, []string{"dump-autoload"}, inDir(dir))
	if r.code != 1 || !strings.Contains(r.stdout, `Make sure to run a "pico install"`) {
		t.Fatalf("code %d\n%s\n%s", r.code, r.stdout, r.stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "vendor", "composer", "autoload_static.php")); err != nil {
		t.Error(err)
	}
}

// An installed plugin allow-plugins doesn't list stops a noninteractive dump-autoload before it writes, as
// loading the plugins does in Composer.
func TestDumpAutoloadBlocksUntrustedPlugins(t *testing.T) {
	tests := []struct {
		name     string
		manifest map[string]any
		libType  string
		args     []string
		message  string
	}{
		{"plugin", nil, "composer-plugin", nil, "acme/lib contains a Composer plugin which is blocked by your allow-plugins config"},
		{"no plugins", nil, "composer-plugin", []string{"--no-plugins"}, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := installProject(t, test.manifest, test.libType)
			if r := runApp(t, []string{"install", "--no-scripts", "--no-plugins"}, inDir(dir)); r.code != 0 {
				t.Fatalf("install: code %d\n%s", r.code, r.stderr)
			}
			static := filepath.Join(dir, "vendor", "composer", "autoload_static.php")
			if err := os.Remove(static); err != nil {
				t.Fatal(err)
			}
			r := runApp(t, append([]string{"dump-autoload"}, test.args...), inDir(dir))
			if test.message == "" {
				if r.code != 0 {
					t.Fatalf("code %d\n%s", r.code, r.stderr)
				}
				return
			}
			if r.code != 1 || !strings.Contains(oneLine(r.stderr), test.message) {
				t.Fatalf("code %d\n%s", r.code, r.stderr)
			}
			if _, err := os.Stat(static); err == nil {
				t.Error("the autoloader was written")
			}
		})
	}
}

// A dump that reuses the previous one reports the same class count and ambiguity.
func TestRepeatedDumpReportsTheSameResult(t *testing.T) {
	dir := installProject(t, map[string]any{"autoload": map[string]any{"classmap": []any{"lib/"}}}, "library")
	for _, name := range []string{"one", "two"} {
		writeFile(t, filepath.Join(dir, "lib", name, "Twice.php"), []byte("<?php\nclass Twice {}\n"))
	}
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	for range 2 {
		r := runApp(t, []string{"dump-autoload", "-o", "--strict-ambiguous"}, inDir(dir))
		if r.code != 2 || !strings.Contains(r.stdout, "containing 3 classes") {
			t.Fatalf("code %d\n%s\n%s", r.code, r.stdout, r.stderr)
		}
	}
}
