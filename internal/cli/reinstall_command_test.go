package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A file edited in vendor/ gets its original content back, in every store mode, and the store keeps it.
func TestReinstallRestoresEditedFiles(t *testing.T) {
	for _, mode := range []string{"", "copy", "hardlink"} {
		t.Run("mode "+mode, func(t *testing.T) {
			dir := installProject(t, nil, "library")
			env := withEnv("PICO_STORE_MODE", mode)
			if r := runApp(t, []string{"install"}, inDir(dir), env); r.code != 0 {
				t.Fatalf("install: code %d\n%s", r.code, r.stderr)
			}
			thing := filepath.Join(dir, "vendor", "acme", "lib", "src", "Thing.php")
			original, err := os.ReadFile(thing)
			if err != nil {
				t.Fatal(err)
			}
			// Writing in place, not replacing the file, changes a hardlinked store entry too.
			f, err := os.OpenFile(thing, os.O_WRONLY|os.O_TRUNC, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = f.WriteString("<?php // edited\n")
			_ = f.Close()

			for range 2 {
				if r := runApp(t, []string{"reinstall", "acme/lib"}, inDir(dir), env); r.code != 0 {
					t.Fatalf("reinstall: code %d\n%s", r.code, r.stderr)
				}
				if got, _ := os.ReadFile(thing); string(got) != string(original) {
					t.Fatalf("Thing.php is %q", got)
				}
			}
		})
	}
}

// Install scripts and an installed plugin stop reinstall before it changes vendor/.
func TestReinstallRejectsScriptsAndPlugins(t *testing.T) {
	tests := []struct {
		name     string
		manifest map[string]any
		libType  string
		args     []string
		message  string
	}{
		{"scripts", map[string]any{"scripts": map[string]any{"post-install-cmd": "echo hi"}}, "library", nil, "This project defines post-install-cmd scripts"},
		{"no scripts", map[string]any{"scripts": map[string]any{"post-install-cmd": "echo hi"}}, "library", []string{"--no-scripts"}, ""},
		{"plugin", nil, "composer-plugin", nil, "This project installs the plugins acme/lib"},
		{"no plugins", nil, "composer-plugin", []string{"--no-plugins"}, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := installProject(t, test.manifest, test.libType)
			if r := runApp(t, []string{"install", "--no-scripts", "--no-plugins"}, inDir(dir)); r.code != 0 {
				t.Fatalf("install: code %d\n%s", r.code, r.stderr)
			}
			marker := filepath.Join(dir, "vendor", "acme", "lib", "marker")
			writeFile(t, marker, nil)
			r := runApp(t, append([]string{"reinstall", "acme/lib"}, test.args...), inDir(dir))
			if test.message == "" {
				if r.code != 0 {
					t.Fatalf("code %d\n%s", r.code, r.stderr)
				}
				return
			}
			if r.code != 1 || !strings.Contains(oneLine(r.stderr), test.message) {
				t.Fatalf("code %d\n%s", r.code, r.stderr)
			}
			if _, err := os.Stat(marker); err != nil {
				t.Error("vendor/acme/lib was reinstalled")
			}
		})
	}
}
