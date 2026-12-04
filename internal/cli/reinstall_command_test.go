package cli

import (
	"os"
	"path/filepath"
	"slices"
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

// An installed plugin allow-plugins doesn't list stops a noninteractive reinstall before it changes vendor/.
func TestReinstallBlocksUntrustedPlugins(t *testing.T) {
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

// A reinstall that fails keeps every package it removed installed, a copied path package and a
// metapackage included.
func TestFailedReinstallKeepsThePackages(t *testing.T) {
	root := t.TempDir()
	lib, dir := filepath.Join(root, "lib"), filepath.Join(root, "app")
	writeFile(t, filepath.Join(lib, "composer.json"), []byte(`{"name": "acme/lib", "version": "1.0.0"}`))
	writeFile(t, filepath.Join(lib, "src", "Thing.php"), []byte("<?php class Thing {}\n"))
	writeFile(t, filepath.Join(dir, "composer.json"), []byte(`{"name": "acme/app", "version": "1.0.0",
		"repositories": [{"packagist.org": false}, {"type": "path", "url": "../lib", "options": {"symlink": false}},
			{"type": "package", "package": {"name": "acme/meta", "version": "1.0.0", "type": "metapackage", "require": {"acme/lib": "1.0.0"}}}],
		"require": {"acme/meta": "1.0.0"}}`))
	t.Chdir(dir)
	if r := runApp(t, []string{"update"}, inDir(dir)); r.code != 0 {
		t.Fatalf("update: code %d\n%s", r.code, r.stderr)
	}
	if err := os.Rename(lib, lib+"-gone"); err != nil {
		t.Fatal(err)
	}
	if r := runApp(t, []string{"reinstall", "acme/*"}, inDir(dir)); r.code != 1 || !strings.Contains(r.stderr, `Source path "../lib" is not found for package acme/lib`) {
		t.Fatalf("reinstall: code %d\n%s", r.code, r.stderr)
	}
	if names := installedNames(t, dir); !slices.Equal(names, []string{"acme/lib", "acme/meta"}) {
		t.Errorf("installed.json records %v", names)
	}
	if _, err := os.Stat(filepath.Join(dir, "vendor", "acme", "lib", "src", "Thing.php")); err != nil {
		t.Error(err)
	}
}
