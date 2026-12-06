package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/WendellAdriel/pico/internal/testvcs"
)

// workspaceProject writes a workspace of a library and two applications that use it through a path
// repository. The applications lock different major versions of acme/shared, and all three lock the same
// acme/common, from one server that counts requests. It returns the workspace and the request counter.
func workspaceProject(t *testing.T, root string) (dir string, requests *atomic.Int32) {
	t.Helper()
	requests = &atomic.Int32{}
	files := map[string][]byte{
		"/common.zip":   gateZip(t, map[string]string{"composer.json": `{"name": "acme/common"}`, "src/Common.php": "<?php // common\n"}),
		"/shared-1.zip": gateZip(t, map[string]string{"composer.json": `{"name": "acme/shared"}`, "VERSION": "1"}),
		"/shared-2.zip": gateZip(t, map[string]string{"composer.json": `{"name": "acme/shared"}`, "VERSION": "2"}),
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = w.Write(files[r.URL.Path])
	}))
	t.Cleanup(server.Close)
	dist := func(name, version, file string) string {
		return `{"name": "` + name + `", "version": "` + version + `", "dist": {"type": "zip", "url": "` + server.URL + file + `", "reference": "` + version + `"}}`
	}
	packages := `{"packagist.org": false}, {"type": "package", "package": [` + dist("acme/common", "1.0.0", "/common.zip") + `, ` +
		dist("acme/shared", "1.0.0", "/shared-1.zip") + `, ` + dist("acme/shared", "2.0.0", "/shared-2.zip") + `]}`
	settings := `"config": {"secure-http": false}`
	dir = filepath.Join(root, "shop")
	writeGateFile(t, filepath.Join(dir, "pico.config.yaml"), "workspace: [apps/*, packages/*]\n")
	writeGateFile(t, filepath.Join(dir, "packages", "lib", "composer.json"), `{"name": "acme/lib", "version": "1.0.0", `+settings+
		`, "require": {"acme/common": "^1.0"}, "repositories": [`+packages+`]}`)
	for app, shared := range map[string]string{"one": "^1.0", "two": "^2.0"} {
		writeGateFile(t, filepath.Join(dir, "apps", app, "composer.json"), `{"name": "acme/`+app+`", "version": "1.0.0", `+settings+
			`, "require": {"acme/lib": "^1.0", "acme/shared": "`+shared+`"}, "repositories": [{"type": "path", "url": "../../packages/lib"}, `+packages+`]}`)
	}
	return dir, requests
}

// The Phase 14 exit gate: a workspace installs its members online, at once, each in its own vendor/, with
// incompatible versions side by side and shared files linked from one store entry. With the store restored
// on a clean machine, the whole workspace installs again from its lock files with the network cut off.
func TestWorkspaceInstallsOnlineAndOffline(t *testing.T) {
	testvcs.Require(t, "tar")
	prefix := sandbox(t)
	// Hardlinks make shared store files one inode on every filesystem; APFS clones share blocks under new inodes.
	t.Setenv("PICO_STORE_MODE", "hardlink")
	root := t.TempDir()
	dir, requests := workspaceProject(t, root)
	members := []string{"packages/lib", "apps/one", "apps/two"}

	developer := machine(filepath.Join(root, "developer"))
	if r := developer.pico(t, dir, nil, "ws", "--jobs", "3", "install"); r.code != 0 {
		t.Fatalf("online workspace install: code %d\n%s", r.code, r.stderr)
	}
	check := func(stage string) {
		t.Helper()
		for app, want := range map[string]string{"one": "1", "two": "2"} {
			if got, err := os.ReadFile(filepath.Join(dir, "apps", app, "vendor", "acme", "shared", "VERSION")); err != nil || string(got) != want {
				t.Errorf("%s: apps/%s has acme/shared %q, %v", stage, app, got, err)
			}
			if target, err := os.Readlink(filepath.Join(dir, "apps", app, "vendor", "acme", "lib")); err != nil || !strings.HasSuffix(target, "/packages/lib/") {
				t.Errorf("%s: apps/%s links acme/lib to %q, %v", stage, app, target, err)
			}
		}
		// Every member has its own vendor/ and project lock; the files of acme/common are one store file.
		var inode uint64
		for _, member := range members {
			info, err := os.Stat(filepath.Join(dir, member, "vendor", "acme", "common", "src", "Common.php"))
			if err != nil {
				t.Fatalf("%s: %v", stage, err)
			}
			stat, _ := info.Sys().(*syscall.Stat_t)
			if inode == 0 {
				inode = stat.Ino
			} else if stat.Ino != inode {
				t.Errorf("%s: %s has its own copy of acme/common", stage, member)
			}
			if _, err := os.Stat(filepath.Join(dir, member, "vendor", ".pico", "project.lock")); err != nil {
				t.Errorf("%s: %v", stage, err)
			}
		}
		if _, err := os.Stat(filepath.Join(dir, "vendor")); err == nil {
			t.Errorf("%s: the workspace root got a vendor/", stage)
		}
	}
	check("online")

	for _, member := range members {
		if err := os.RemoveAll(filepath.Join(dir, member, "vendor")); err != nil {
			t.Fatal(err)
		}
	}
	archive := filepath.Join(root, "store.tgz")
	tar := exec.CommandContext(t.Context(), "tar", "-czf", archive, "-C", string(developer), "store") // #nosec G204 -- fixed paths.
	if out, err := tar.CombinedOutput(); err != nil {
		t.Fatalf("tar: %v\n%s", err, out)
	}
	requests.Store(0)
	ci := restore(t, archive, filepath.Join(root, "ci"))
	if r := ci.pico(t, dir, prefix, "ws", "--jobs", "3", "install", "--frozen", "--offline"); r.code != 0 {
		t.Fatalf("offline workspace install: code %d\n%s", r.code, r.stderr)
	}
	check("offline")
	if requests.Load() != 0 {
		t.Errorf("%d requests reached the package server", requests.Load())
	}
}
