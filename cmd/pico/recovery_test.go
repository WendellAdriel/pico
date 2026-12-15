package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/WendellAdriel/pico/internal/testvcs"
)

// recoveryProject writes a project of three packages, acme/a, b and c, at the versions manifest lists,
// served from a local server. A root script holds each command at its first package event (BLOCK).
func recoveryProject(t *testing.T, root string) (m machine, project string, manifest func(versions ...string)) {
	t.Helper()
	zips := map[string][]byte{}
	for _, name := range []string{"a", "b", "c"} {
		for _, v := range []string{"1.0.0", "1.1.0"} {
			zips["/"+name+"-"+v+".zip"] = gateZip(t, map[string]string{
				"composer.json":      `{"name": "acme/` + name + `"}`,
				"src/Version.php":    "<?php return '" + name + " " + v + "';\n",
				"src/only-" + v + "": v,
			})
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(zips[r.URL.Path]) }))
	t.Cleanup(server.Close)

	m = machine(filepath.Join(root, "machine"))
	project = filepath.Join(root, "app")
	// With BLOCK set, the first package event records itself in TRACE and waits until RELEASE exists.
	hold := `if [ -n "$BLOCK" ]; then echo landed >> "$TRACE"; while [ ! -e "$RELEASE" ]; do sleep 0.05; done; fi`
	manifest = func(versions ...string) {
		t.Helper()
		var list []any
		for _, name := range []string{"a", "b", "c"} {
			for _, v := range versions {
				list = append(list, map[string]any{"name": "acme/" + name, "version": v,
					"dist": map[string]any{"type": "zip", "url": server.URL + "/" + name + "-" + v + ".zip", "reference": v}})
			}
		}
		data, err := json.MarshalIndent(map[string]any{
			"name": "acme/app", "version": "1.0.0",
			"repositories": []any{map[string]any{"packagist.org": false}, map[string]any{"type": "package", "package": list}},
			"require":      map[string]any{"acme/a": "^1.0", "acme/b": "^1.0", "acme/c": "^1.0"},
			"config":       map[string]any{"secure-http": false},
			"scripts":      map[string]any{"post-package-install": hold, "post-package-update": hold},
		}, "", "    ")
		if err != nil {
			t.Fatal(err)
		}
		writeGateFile(t, filepath.Join(project, "composer.json"), string(data))
	}
	return m, project, manifest
}

// A pico install or update killed with SIGKILL while it installs packages leaves vendor half done. The
// next install repairs it: it exits 0, leaves what the same command run to the end leaves, keeps no
// transaction folder, and the store still verifies.
func TestKilledInstallIsRepairedByTheNextRun(t *testing.T) {
	testvcs.Require(t, "php")
	root := t.TempDir()
	m, project, manifest := recoveryProject(t, root)
	trace := filepath.Join(root, "trace")
	run := func(args ...string) {
		t.Helper()
		if r := m.pico(t, project, nil, args...); r.code != 0 {
			t.Fatalf("pico %s: code %d\n%s", strings.Join(args, " "), r.code, r.stderr)
		}
	}

	manifest("1.0.0")
	run("update", "--no-install")
	for _, step := range []struct {
		name string
		args []string
		// before changes the project first: the update finds newer versions.
		before func()
	}{
		{"install", []string{"install"}, nil},
		{"update", []string{"update"}, func() { manifest("1.0.0", "1.1.0") }},
	} {
		t.Run(step.name, func(t *testing.T) {
			if step.before != nil {
				step.before()
			}
			// The control copy runs the same command to the end, so it keeps the same history.
			control := filepath.Join(root, "control-"+step.name)
			if err := os.CopyFS(control, os.DirFS(project)); err != nil {
				t.Fatal(err)
			}
			if r := m.pico(t, control, nil, step.args...); r.code != 0 {
				t.Fatalf("control %s: code %d\n%s", step.name, r.code, r.stderr)
			}
			_ = os.Remove(trace)
			killDuringFirstPackageEvent(t, m, project, trace, step.args)
			if installed := readInstalledNames(t, project); len(installed) == 3 && step.name == "install" {
				t.Fatalf("installed.json lists every package, so the kill came too late: %v", installed)
			}
			run("install")
			if _, err := os.Stat(filepath.Join(project, "vendor", "composer", ".pico-tx")); !os.IsNotExist(err) {
				t.Errorf("vendor/composer/.pico-tx is still there: %v", err)
			}
			got, want := projectTree(t, project), projectTree(t, control)
			for path, entry := range want {
				if got[path] != entry {
					t.Errorf("%s: %q after the repair, %q without the kill", path, got[path], entry)
				}
			}
			for path := range got {
				if _, ok := want[path]; !ok {
					t.Errorf("%s is left over after the repair", path)
				}
			}
			if r := m.pico(t, project, nil, "store", "verify"); r.code != 0 {
				t.Errorf("store verify: code %d\n%s%s", r.code, r.stdout, r.stderr)
			}
		})
	}
}

// heldRun is a pico process that a root script holds at its first package event.
type heldRun struct {
	cmd    *exec.Cmd
	done   chan error
	output *strings.Builder
}

// startHeld runs pico with BLOCK set and waits until its first package event holds it. The hold ends when
// release exists; with release empty it lasts until the process is killed.
func startHeld(t *testing.T, m machine, project, trace, release string, args []string) heldRun {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), picoBinary, args...) // #nosec G204 -- the binary built for this test.
	cmd.Dir, cmd.Env = project, append(m.env(), "BLOCK=1", "TRACE="+trace, "RELEASE="+release)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	run := heldRun{cmd: cmd, done: make(chan error, 1), output: &strings.Builder{}}
	cmd.Stdout, cmd.Stderr = run.output, run.output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	go func() { run.done <- cmd.Wait() }()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if data, _ := os.ReadFile(trace); strings.Contains(string(data), "landed") { // #nosec G304 -- the test's own file.
			return run
		}
		select {
		case err := <-run.done:
			t.Fatalf("pico %v ended before a package event (%v):\n%s", args, err, run.output.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("no package event within 30 s:\n%s", run.output.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// killDuringFirstPackageEvent kills a held pico and every process it started with SIGKILL.
func killDuringFirstPackageEvent(t *testing.T, m machine, project, trace string, args []string) {
	t.Helper()
	run := startHeld(t, m, project, trace, "", args)
	if err := syscall.Kill(-run.cmd.Process.Pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if err := <-run.done; err == nil {
		t.Fatalf("pico %v finished before the kill:\n%s", args, run.output.String())
	}
}

// Two pico install processes on one project: the second starts while the first installs packages. Both
// exit 0 and leave what one install leaves, and the store still verifies.
func TestConcurrentInstallsOfOneProject(t *testing.T) {
	testvcs.Require(t, "php")
	root := t.TempDir()
	m, project, manifest := recoveryProject(t, root)
	manifest("1.0.0")
	if r := m.pico(t, project, nil, "update", "--no-install"); r.code != 0 {
		t.Fatalf("update --no-install: code %d\n%s", r.code, r.stderr)
	}
	control := filepath.Join(root, "control")
	if err := os.CopyFS(control, os.DirFS(project)); err != nil {
		t.Fatal(err)
	}
	if r := m.pico(t, control, nil, "install"); r.code != 0 {
		t.Fatalf("control install: code %d\n%s", r.code, r.stderr)
	}

	release := filepath.Join(root, "release")
	first := startHeld(t, m, project, filepath.Join(root, "trace"), release, []string{"install"})
	second := exec.CommandContext(t.Context(), picoBinary, "install") // #nosec G204 -- the binary built for this test.
	second.Dir, second.Env = project, m.env()
	var secondOutput strings.Builder
	second.Stdout, second.Stderr = &secondOutput, &secondOutput
	if err := second.Start(); err != nil {
		t.Fatal(err)
	}
	secondDone := make(chan error, 1)
	go func() { secondDone <- second.Wait() }()
	// Give the second install time to reach the project while the first holds it. The project lock keeps it
	// waiting until the first is done.
	time.Sleep(500 * time.Millisecond)
	select {
	case err := <-secondDone:
		t.Fatalf("the second install ended (%v) while the first held the project:\n%s", err, secondOutput.String())
	default:
	}
	writeGateFile(t, release, "")
	for name, wait := range map[string]struct {
		done   chan error
		output *strings.Builder
	}{"first": {first.done, first.output}, "second": {secondDone, &secondOutput}} {
		select {
		case err := <-wait.done:
			if err != nil {
				t.Errorf("the %s install failed (%v):\n%s", name, err, wait.output.String())
			}
		case <-time.After(60 * time.Second):
			t.Fatalf("the %s install still runs after 60 s:\n%s", name, wait.output.String())
		}
	}
	got, want := projectTree(t, project), projectTree(t, control)
	for path, entry := range want {
		if got[path] != entry {
			t.Errorf("%s: %q after two installs at once, %q after one", path, got[path], entry)
		}
	}
	for path := range got {
		if _, ok := want[path]; !ok {
			t.Errorf("%s is left over after two installs at once", path)
		}
	}
	if r := m.pico(t, project, nil, "store", "verify"); r.code != 0 {
		t.Errorf("store verify: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func readInstalledNames(t *testing.T, project string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(project, "vendor", "composer", "installed.json")) // #nosec G304 -- the test's project.
	if err != nil {
		return nil
	}
	var installed struct {
		Packages []struct{ Name string } `json:"packages"`
	}
	if err := json.Unmarshal(data, &installed); err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(installed.Packages))
	for _, p := range installed.Packages {
		names = append(names, p.Name)
	}
	return names
}

// projectTree describes every entry of the project by mode and content hash.
func projectTree(t *testing.T, project string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	vendor := project
	err := filepath.WalkDir(vendor, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(vendor, path)
		if entry.IsDir() {
			tree[rel] = "dir"
			return nil
		}
		data, err := os.ReadFile(path) // #nosec G304 G122 -- the test's project.
		if err != nil {
			return err
		}
		sum := sha256.Sum256([]byte(strings.ReplaceAll(string(data), project, "<project>")))
		tree[rel] = fmt.Sprintf("%o %s", info.Mode().Perm(), hex.EncodeToString(sum[:8]))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}
