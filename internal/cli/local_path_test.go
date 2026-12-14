package cli

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// A package from an http(s) Composer repository that points to this machine is refused before anything is
// locked (Composer a0cbd0659); the same package from a local repository locks.
func TestUpdateRefusesLocalPathsFromRemoteRepositories(t *testing.T) {
	var version, mirrors map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/packages.json" {
			http.NotFound(w, r)
			return
		}
		body := map[string]any{"packages": map[string]any{"acme/tool": map[string]any{"1.2.0": version}}}
		if mirrors != nil {
			body["mirrors"] = []any{mirrors}
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	defer server.Close()
	base := func() map[string]any {
		return map[string]any{"name": "acme/tool", "version": "1.2.0", "type": "library"}
	}
	for _, c := range []struct {
		name, want, card string
		edit             func(v map[string]any)
	}{
		{"path dist", "has a path dist, which is only allowed in local repositories.", "its dist is a path on this machine.",
			func(v map[string]any) { v["dist"] = map[string]any{"type": "path", "url": "../tool"} }},
		{"file dist url", "has a dist.url pointing to a local path, which is only allowed in local repositories: FILE:///srv/tool.zip", "its dist URL points to a path on this machine: FILE:///srv/tool.zip",
			func(v map[string]any) { v["dist"] = map[string]any{"type": "zip", "url": "FILE:///srv/tool.zip"} }},
		{"absolute source url", "has a source.url pointing to a local path, which is only allowed in local repositories:  /srv/tool", "its source URL points to a path on this machine:  /srv/tool",
			func(v map[string]any) {
				v["source"] = map[string]any{"type": "git", "url": " /srv/tool", "reference": strings.Repeat("a", 40)}
			}},
		{"relative dist url", "has a dist.url pointing to a local path, which is only allowed in local repositories: dists/tool.zip", "its dist URL points to a path on this machine: dists/tool.zip",
			func(v map[string]any) { v["dist"] = map[string]any{"type": "zip", "url": "dists/tool.zip"} }},
		{"local dist mirror", "has a dist mirror pointing to a local path, which is only allowed in local repositories: file:///srv/%package%.zip", "its dist mirror points to a path on this machine: file:///srv/%package%.zip",
			func(v map[string]any) {
				v["dist"] = map[string]any{"type": "zip", "url": server.URL + "/tool.zip"}
				mirrors = map[string]any{"dist-url": "file:///srv/%package%.zip"}
			}},
		{"remote dist url", "", "", func(v map[string]any) {
			v["dist"] = map[string]any{"type": "zip", "url": server.URL + "/tool.zip"}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			version, mirrors = base(), nil
			c.edit(version)
			dir := t.TempDir()
			t.Chdir(dir)
			manifest, _ := json.Marshal(map[string]any{
				"require":      map[string]any{"acme/tool": "1.2.0"},
				"repositories": []any{map[string]any{"type": "composer", "url": server.URL}, map[string]any{"packagist.org": false}},
				"config":       map[string]any{"secure-http": false},
			})
			writeFile(t, filepath.Join(dir, "composer.json"), manifest)
			home := t.TempDir()
			options := []runOption{inDir(dir), withEnv("HOME", home), withEnv("COMPOSER_HOME", home)}
			r := runApp(t, []string{"update", "--no-install"}, options...)
			_, lockErr := os.Stat(filepath.Join(dir, "pico.lock"))
			if c.want == "" {
				if r.code != 0 || lockErr != nil {
					t.Fatalf("a remote URL must lock: code %d, lock %v\n%s", r.code, lockErr, r.stderr)
				}
				return
			}
			want := PicoWording("acme/tool from composer repo (" + server.URL + ") " + c.want)
			if r.code == 0 || lockErr == nil || !strings.Contains(oneLine(r.stderr), oneLine(want)) {
				t.Fatalf("code %d, lock %v; want a refusal with %q:\n%s", r.code, lockErr, want, r.stderr)
			}
			drawn := oneLine(ansi.Strip(runApp(t, []string{"update", "--no-install"}, append(options, withTerminals(), withEnv("TERM", "xterm-256color"))...).stderr))
			if !strings.Contains(drawn, "Local path in remote package") || !strings.Contains(drawn, oneLine(c.card)) || strings.Contains(drawn, "only allowed in local repositories") {
				t.Errorf("terminal must draw Pico's card with %q:\n%s", c.card, drawn)
			}
		})
	}
}

// An archive whose only top-level entry is a symlink to a directory fails the install and leaves no
// package dir (Composer a0cbd0659).
func TestInstallRefusesAnArchiveWithASymlinkedRoot(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	header := &zip.FileHeader{Name: "pkg", Method: zip.Store}
	header.SetMode(fs.ModeSymlink | 0o777)
	f, err := w.CreateHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte("."))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "dist", "tool.zip"), archive.Bytes())
	tool := map[string]any{"name": "acme/tool", "version": "1.2.0", "dist": map[string]any{"type": "zip", "url": "dist/tool.zip"}}
	manifest, _ := json.Marshal(map[string]any{
		"require":      map[string]any{"acme/tool": "1.2.0"},
		"repositories": []any{map[string]any{"packagist.org": false}, map[string]any{"type": "package", "package": []any{tool}}},
	})
	writeFile(t, filepath.Join(dir, "composer.json"), manifest)
	home := t.TempDir()
	options := []runOption{inDir(dir), withEnv("HOME", home), withEnv("COMPOSER_HOME", home)}

	r := runApp(t, []string{"update"}, options...)
	want := "Installing acme/tool-1.2.0.0 failed as its archive contains a single top-level symlink instead of a directory, invalid package."
	if r.code == 0 || !strings.Contains(oneLine(r.stderr), want) {
		t.Fatalf("code %d; want %q:\n%s", r.code, want, r.stderr)
	}
	if _, err := os.Lstat(filepath.Join(dir, "vendor", "acme", "tool")); err == nil {
		t.Error("the refused package was installed")
	}
	for _, generated := range []string{"pico.lock", "pico.config.yaml"} {
		_ = os.Remove(filepath.Join(dir, generated))
	}
	drawn := oneLine(ansi.Strip(runApp(t, []string{"update"}, append(options, withTerminals(), withEnv("TERM", "xterm-256color"))...).stderr))
	if !strings.Contains(drawn, "Unsafe package archive") || !strings.Contains(drawn, "The archive of acme/tool 1.2.0 holds a single symlink") || strings.Contains(drawn, "invalid package") || strings.Contains(drawn, "Can't download") {
		t.Errorf("terminal must draw Pico's card:\n%s", drawn)
	}
}

// A symlinked path package's shell bin that cannot run gets Pico's card with the chmod step on a terminal,
// and Composer's line piped; its mode stays (Composer a0cbd0659, released in 2.11.4).
func TestInstallWarnsAboutANonExecutableBinOfASymlinkedPackage(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	source := filepath.Join(dir, "packages", "cli")
	writeFile(t, filepath.Join(source, "composer.json"), []byte(`{"name": "acme/cli", "version": "1.0.0", "bin": ["bin/cli.sh"]}`))
	writeFile(t, filepath.Join(source, "bin", "cli.sh"), []byte("#!/bin/sh\necho hi\n"))
	writeFile(t, filepath.Join(dir, "composer.json"), []byte(`{"require": {"acme/cli": "1.0.0"}, "repositories": [{"packagist.org": false},
		{"type": "path", "url": "packages/cli", "options": {"symlink": true}}]}`))
	home := t.TempDir()
	options := []runOption{inDir(dir), withEnv("HOME", home), withEnv("COMPOSER_HOME", home)}

	r := runApp(t, []string{"update"}, options...)
	want := PicoWording("    Bin bin/cli.sh for package acme/cli is not executable, and Composer does not change the permissions of a symlinked package's files. Make it executable in its source directory.\n")
	if r.code != 0 || !strings.Contains(r.stderr, want) {
		t.Fatalf("code %d; want %q:\n%s", r.code, want, r.stderr)
	}
	if info, err := os.Stat(filepath.Join(source, "bin", "cli.sh")); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("the source bin's mode changed: %v, %v", info.Mode().Perm(), err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "vendor")); err != nil {
		t.Fatal(err)
	}
	drawn := oneLine(ansi.Strip(runApp(t, []string{"install"}, append(options, withTerminals(), withEnv("TERM", "xterm-256color"))...).stderr))
	real, _ := filepath.EvalSymlinks(filepath.Join(source, "bin", "cli.sh"))
	// The card wraps a long path, so the parts are compared without spaces.
	for _, part := range []string{"Bin is not executable", "acme/cli is a symlinked path package, so Pico leaves the permissions of bin/cli.sh alone.", "› chmod +x " + real} {
		if !strings.Contains(strings.ReplaceAll(drawn, " ", ""), strings.ReplaceAll(part, " ", "")) {
			t.Errorf("terminal must show %q:\n%s", part, drawn)
		}
	}
	if strings.Contains(drawn, "symlinked package's files") {
		t.Errorf("terminal shows Composer's sentence:\n%s", drawn)
	}
}
