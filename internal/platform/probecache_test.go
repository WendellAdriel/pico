package platform

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/WendellAdriel/pico/internal/filesig"
	"github.com/WendellAdriel/pico/internal/testphp"
)

// rewriteCachedProbe edits the single cached probe in dir.
func rewriteCachedProbe(t *testing.T, dir string, edit func(*cachedProbe, map[string]any)) {
	t.Helper()
	paths, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(paths) != 1 {
		t.Fatalf("found %d cached probes, want 1", len(paths))
	}
	data, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	var cached cachedProbe
	var output map[string]any
	if err := json.Unmarshal(data, &cached); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(cached.Output, &output); err != nil {
		t.Fatal(err)
	}
	edit(&cached, output)
	if cached.Output, err = json.Marshal(output); err != nil {
		t.Fatal(err)
	}
	if data, err = json.Marshal(cached); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths[0], data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// A cached probe answers while every file PHP loaded is unchanged, and PHP is probed again once one
// changes or the startup environment differs.
func TestCachedProbeFollowsTheFilesPHPLoaded(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux probes list every file PHP mapped, so only they are cached")
	}
	php, dir := testphp.Binary(), t.TempDir()
	probe := func(environ []string) int64 {
		t.Helper()
		facts, err := CachedProbe(t.Context(), php, dir, environ)
		if err != nil {
			t.Fatal(err)
		}
		return facts.PHPVersionID
	}
	real := probe(nil)

	// A file PHP loaded, old enough for its timestamps to show the next change.
	loaded := filepath.Join(t.TempDir(), "loaded.ini")
	if err := os.WriteFile(loaded, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(loaded, old, old); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(loaded)
	if err != nil {
		t.Fatal(err)
	}
	rewriteCachedProbe(t, dir, func(cached *cachedProbe, output map[string]any) {
		output["phpVersionId"] = 10101
		cached.Files[loaded] = filesig.Of(info).String()
	})
	if got := probe(nil); got != 10101 {
		t.Fatalf("PHP_VERSION_ID is %d, want the cached 10101", got)
	}
	if got := probe(append(os.Environ(), "PHP_INI_SCAN_DIR="+t.TempDir())); got != real {
		t.Fatalf("PHP_VERSION_ID under another startup environment is %d, want the probed %d", got, real)
	}

	if err := os.WriteFile(loaded, []byte("; changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := probe(nil); got != real {
		t.Fatalf("PHP_VERSION_ID after a loaded file changed is %d, want the probed %d", got, real)
	}
}

// The php shim on PATH is a link to Pico, so FindPHP passes it for the real PHP behind it.
func TestFindPHPSkipsLinksToPico(t *testing.T) {
	root := t.TempDir()
	shim, bin := filepath.Join(root, "shim"), filepath.Join(root, "bin")
	for _, dir := range []string{shim, bin} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, filepath.Join(shim, "php")); err != nil {
		t.Fatal(err)
	}
	php := filepath.Join(bin, "php")
	if err := os.WriteFile(php, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := shim + string(os.PathListSeparator) + bin
	if got := FindPHP(func(key string) (string, bool) { return path, key == "PATH" }); got != php {
		t.Errorf("FindPHP = %q, want %q", got, php)
	}
}
