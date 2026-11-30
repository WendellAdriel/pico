package autoload

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WendellAdriel/pico/internal/classmap"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/ui"
)

// settle waits out the window in which a file's timestamps cannot be trusted to show another change.
func settle() { time.Sleep(50 * time.Millisecond) }

func memoOptions(project string) Options {
	return Options{DevMode: ptr(true), Optimize: true, Suffix: "Memo", VendorDir: filepath.Join(project, "vendor"), Cwd: project}
}

// dumpProject dumps the test project's autoloader, through the cache at cachePath unless it is "", and
// returns the files it leaves in vendor/composer and vendor/autoload.php.
func dumpProject(t *testing.T, project, cachePath string, opts Options) map[string]string {
	t.Helper()
	return dumpProjectAs(t, project, cachePath, opts, false)
}

// dumpProjectAs is dumpProject, after writing installed.json first as an install does when installing is
// true.
func dumpProjectAs(t *testing.T, project, cachePath string, opts Options, installing bool) map[string]string {
	t.Helper()
	manifest, err := phpjson.DecodeString(projectManifest, true)
	if err != nil {
		t.Fatal(err)
	}
	root, err := packages.Loader{LoadOptions: true}.Load(manifest.(*phpjson.Array), packages.KindRoot)
	if err != nil {
		t.Fatal(err)
	}
	if cachePath != "" {
		opts.Cache = classmap.OpenCache(cachePath)
	}
	vendor := filepath.Join(project, "vendor")
	local := repository.NewInstalledFilesystem(filepath.Join(vendor, "composer", "installed.json"))
	if installing {
		if err := local.Write(true, vendorPaths(vendor), project); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Dump(&ui.IO{Err: &bytes.Buffer{}, Verbosity: ui.Normal}, local, root, vendorPaths(vendor), opts); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	paths, _ := filepath.Glob(filepath.Join(vendor, "composer", "*"))
	for _, path := range append(paths, filepath.Join(vendor, "autoload.php")) {
		content, err := os.ReadFile(path) // #nosec G304 -- a file the test's dump wrote.
		if err != nil {
			t.Fatal(err)
		}
		files[filepath.Base(path)] = string(content)
	}
	return files
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A dump reused from the cache after a change must write what a dump without the cache writes.
func TestMemoizedDumpFollowsChanges(t *testing.T) {
	cases := []struct {
		name   string
		change func(t *testing.T, project string, opts *Options)
	}{
		{"nothing changed", func(*testing.T, string, *Options) {}},
		{"class added under a PSR-4 directory", func(t *testing.T, project string, _ *Options) {
			writeFile(t, filepath.Join(project, "src", "Added.php"), "<?php\nnamespace App;\nclass Added {}\n")
		}},
		{"class renamed in a class map file", func(t *testing.T, project string, _ *Options) {
			writeFile(t, filepath.Join(project, "classes", "Map.php"), "<?php\nclass Renamed {}\n")
		}},
		{"package file removed", func(t *testing.T, project string, _ *Options) {
			if err := os.Remove(filepath.Join(project, "vendor", "acme", "b", "res", "Wrong.php")); err != nil {
				t.Fatal(err)
			}
		}},
		{"installed package changed", func(t *testing.T, project string, _ *Options) {
			installed := strings.Replace(installedJSON, `"files": ["functions.php"]`, `"files": []`, 1)
			writeFile(t, filepath.Join(project, "vendor", "composer", "installed.json"), installed)
		}},
		{"option changed", func(_ *testing.T, _ string, opts *Options) { opts.ClassMapAuthoritative = true }},
		{"output deleted", func(t *testing.T, project string, _ *Options) {
			if err := os.Remove(filepath.Join(project, "vendor", "composer", "autoload_static.php")); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			project := writeProject(t)
			t.Chdir(project)
			cachePath := filepath.Join(t.TempDir(), "cache")
			opts := memoOptions(project)
			settle()
			dumpProject(t, project, cachePath, opts)
			settle()

			c.change(t, project, &opts)
			settle()
			got := dumpProject(t, project, cachePath, opts)
			if want := dumpProject(t, project, "", opts); !maps.Equal(got, want) {
				for name := range want {
					if got[name] != want[name] {
						t.Errorf("%s differs from a dump without the cache:\n got: %s\nwant: %s", name, got[name], want[name])
					}
				}
			}
		})
	}
}

// Once its facts have settled, a dump of an unchanged project is reused without saving the cache again,
// and an output deleted since is written back from the cache's copy.
func TestMemoizedDumpIsReused(t *testing.T) {
	project := writeProject(t)
	t.Chdir(project)
	cachePath := filepath.Join(t.TempDir(), "cache")
	opts := memoOptions(project)
	settle()
	want := dumpProject(t, project, cachePath, opts)
	settle()
	dumpProject(t, project, cachePath, opts)
	settle()
	before, err := os.Stat(cachePath)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(filepath.Join(project, "vendor", "composer", "autoload_classmap.php")); err != nil {
		t.Fatal(err)
	}
	if got := dumpProject(t, project, cachePath, opts); !maps.Equal(got, want) {
		t.Error("the reused dump did not leave the files the first dump wrote")
	}
	after, err := os.Stat(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Error("the cache was saved again, so the dump was not reused")
	}
}

// An install and a dump-autoload of the same project reuse each other's dump: an install keys it by the
// installed.json it wrote, and dump-autoload by the same file as it reads it.
func TestMemoizedDumpIsSharedWithInstall(t *testing.T) {
	project := writeProject(t)
	t.Chdir(project)
	cachePath := filepath.Join(t.TempDir(), "cache")
	opts := memoOptions(project)
	settle()
	want := dumpProjectAs(t, project, cachePath, opts, true)
	settle()
	dumpProject(t, project, cachePath, opts)
	settle()
	before, err := os.Stat(cachePath)
	if err != nil {
		t.Fatal(err)
	}

	if got := dumpProjectAs(t, project, cachePath, opts, true); !maps.Equal(got, want) {
		t.Error("the install's dump changed after a dump-autoload")
	}
	after, err := os.Stat(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Error("the cache was saved again, so the install did not reuse the dump-autoload's dump")
	}
}

// A dump carries over the suffix of the autoload.php it replaces, so one reused after vendor/autoload.php
// is deleted must take the lock's hash again, as Composer does.
func TestMemoizedDumpDropsCarriedSuffix(t *testing.T) {
	project := writeProject(t)
	t.Chdir(project)
	cachePath := filepath.Join(t.TempDir(), "cache")
	opts := memoOptions(project)
	opts.Suffix, opts.LockHash = "", "0123abcd"
	writeFile(t, filepath.Join(project, "vendor", "autoload.php"), "<?php\nreturn ComposerAutoloaderInitfeed::getLoader();\n")
	settle()
	if got := dumpProject(t, project, cachePath, opts)["autoload.php"]; !strings.Contains(got, "ComposerAutoloaderInitfeed::") {
		t.Fatalf("the first dump did not carry the suffix over:\n%s", got)
	}
	settle()

	if err := os.Remove(filepath.Join(project, "vendor", "autoload.php")); err != nil {
		t.Fatal(err)
	}
	if got := dumpProject(t, project, cachePath, opts)["autoload.php"]; !strings.Contains(got, "ComposerAutoloaderInit0123abcd::") {
		t.Errorf("the dump after deleting autoload.php kept another suffix:\n%s", got)
	}
}

// The dump after an install that started without vendor/ reuses the install's dump: the suffix it carries
// over is the lock's hash the install wrote.
func TestMemoizedDumpIsReusedAfterAFreshVendor(t *testing.T) {
	project := writeProject(t)
	t.Chdir(project)
	cachePath := filepath.Join(t.TempDir(), "cache")
	opts := memoOptions(project)
	opts.Suffix, opts.LockHash = "", "0123abcd"
	settle()
	dumpProject(t, project, cachePath, opts)
	settle()
	before, err := os.Stat(cachePath)
	if err != nil {
		t.Fatal(err)
	}

	dumpProject(t, project, cachePath, opts)
	after, err := os.Stat(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Error("the cache was saved again, so the dump after the fresh one was not reused")
	}
}
