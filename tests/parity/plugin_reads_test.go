package parity

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestPluginsReadComposerLikeComposer compares what a plugin reads from the Composer object Pico builds
// with Composer's own: config, auth, root, repositories, the local repository and the locker. The pico.yaml
// projects read pico.lock data with composer-lock off, and composer.lock with it on.
func TestPluginsReadComposerLikeComposer(t *testing.T) {
	oracle := pinnedOracle(t)
	pico := Oracle{PHP: buildPico(t), Env: oracle.Env}
	fixture := pluginsFixture(t)
	withUmask022(t)

	prepare := func(t *testing.T, home string) string {
		t.Helper()
		dir := t.TempDir()
		if err := fixture.Prepare(dir); err != nil {
			t.Fatal(err)
		}
		// The root version comes from git, with a branch alias, and the auth from both auth.json files.
		gitCommit(t, dir)
		writeFile(t, dir, "auth.json", `{"http-basic": {"local.example.test": {"username": "local", "password": "secret"}}}`)
		writeFile(t, filepath.Join(home, "composer"), "auth.json", `{"http-basic": {"global.example.test": {"username": "global", "password": "secret"}}}`)
		writeFile(t, filepath.Join(home, "composer"), "config.json", `{"config": {"process-timeout": 123, "sort-packages": true}}`)
		return dir
	}

	composer := oracle
	composer.Home = t.TempDir()
	composerDir := prepare(t, composer.Home)
	if result := mustRun(t, composer, composerDir, []string{"update"}); result.ExitCode != 0 {
		t.Fatalf("composer update exited %d:\n%s", result.ExitCode, result.Stderr)
	}

	for _, project := range []struct {
		name string
		// yaml converts the project to pico.yaml, with composerLock as its composer-lock setting.
		yaml, composerLock bool
	}{
		{"composer.json", false, false},
		{"pico.yaml with pico.lock", true, false},
		{"pico.yaml with composer.lock", true, true},
	} {
		t.Run(project.name, func(t *testing.T) {
			picoOracle := pico
			picoOracle.Home = t.TempDir()
			dir := prepare(t, picoOracle.Home)
			if project.yaml {
				runPico(t, picoOracle, dir, "init")
				if project.composerLock {
					settings := strings.Replace(string(readFile(t, dir, "pico.config.yaml")), "composer-lock: false", "composer-lock: true", 1)
					writeFile(t, dir, "pico.config.yaml", settings)
				}
			}
			runPico(t, picoOracle, dir, "update")
			if project.yaml && project.composerLock != fileExists(dir, "composer.lock") {
				t.Fatalf("composer-lock %t, but composer.lock exists: %t", project.composerLock, fileExists(dir, "composer.lock"))
			}
			// A Factory object's dispatch reaches its own plugins and the root scripts, as Composer's does.
			dispatch := []string{"acme-reads", "--dispatch"}
			want := mustRun(t, composer, composerDir, dispatch)
			got, err := picoOracle.runBinary(context.Background(), dir, dispatch...)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(want.Stdout, "plugin late") || !strings.Contains(want.Stdout, "script post-install-cmd") {
				t.Fatalf("Composer's dispatch reached no listener:\n%s%s", want.Stdout, want.Stderr)
			}
			if got.ExitCode != want.ExitCode {
				t.Errorf("--dispatch: exit %d, Composer %d\n%s", got.ExitCode, want.ExitCode, got.Stderr)
			}
			compareText(t, "--dispatch stdout", got.Stdout, want.Stdout)
			for _, args := range [][]string{{"acme-reads"}, {"acme-reads", "--factory"}} {
				want := mustRun(t, composer, composerDir, args)
				got, err := picoOracle.runBinary(context.Background(), dir, args...)
				if err != nil {
					t.Fatal(err)
				}
				if got.ExitCode != 0 || want.ExitCode != 0 {
					t.Fatalf("%v: exit %d, Composer %d\npico: %s\ncomposer: %s", args, got.ExitCode, want.ExitCode, got.Stderr, want.Stderr)
				}
				// Reading the lock is not an install, so the rebuild from pico.lock warns about nothing.
				if strings.Contains(got.Stderr, "ship no composer.json") {
					t.Errorf("%v: a lock read printed the rebuild's warning:\n%s", args, got.Stderr)
				}
				for _, read := range []string{`"locked": true`, `"prettyVersion": "1.x-dev"`, `"process-timeout": 123`, `local.example.test`, `acme/lib 1.1.0`} {
					if !strings.Contains(want.Stdout, read) {
						t.Fatalf("%v: Composer's report lacks %s:\n%s", args, read, want.Stdout)
					}
				}
				expected := want.Stdout
				if project.yaml {
					// pico init moved auth.json into pico.auth.yaml, so no auth.json is the project's auth source.
					expected = strings.Replace(expected, `"localAuth": "<project>/auth.json"`, `"localAuth": null`, 1)
				}
				compareText(t, strings.Join(args, " ")+" stdout", got.Stdout, expected)
			}
		})
	}
}

// TestPluginsSeeTheLockGoWrites checks a Locker a plugin read before the lock existed: after the update
// writes the lock, isLocked() is true, as Composer's Locker reads the file again.
func TestPluginsSeeTheLockGoWrites(t *testing.T) {
	oracle := pinnedOracle(t)
	oracle.Env = append(oracle.Env, "ACME_LOCK_TRACE=1")
	pico := Oracle{PHP: buildPico(t), Home: t.TempDir(), Env: oracle.Env}
	oracle.Home = t.TempDir()
	trace := func(t *testing.T, run func(dir string, args ...string) Result) string {
		dir := t.TempDir()
		if err := pluginsFixture(t).Prepare(dir); err != nil {
			t.Fatal(err)
		}
		run(dir, "update")
		for _, name := range []string{"composer.lock", "pico.lock"} {
			if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
		var lines []string
		for _, line := range strings.Split(run(dir, "update").Stdout, "\n") {
			if strings.HasPrefix(line, "acme lock ") {
				lines = append(lines, line)
			}
		}
		return strings.Join(lines, "\n")
	}
	want := trace(t, func(dir string, args ...string) Result {
		result := mustRun(t, oracle, dir, args)
		if result.ExitCode != 0 {
			t.Fatalf("composer %v exited %d:\n%s", args, result.ExitCode, result.Stderr)
		}
		return result
	})
	got := trace(t, func(dir string, args ...string) Result {
		result, err := pico.runBinary(context.Background(), dir, args...)
		if err != nil || result.ExitCode != 0 {
			t.Fatalf("pico %v exited %d (%v):\n%s", args, result.ExitCode, err, result.Stderr)
		}
		return result
	})
	if !strings.Contains(want, "acme lock late true") {
		t.Fatalf("Composer's trace lacks the lock after the update:\n%s", want)
	}
	compareText(t, "lock trace", got, want)
}

// gitCommit commits the project with a fixed author and date, so every copy guesses the same root version.
func gitCommit(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "composer.json"}, {"commit", "-q", "-m", "init"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...) // #nosec G204 -- fixed git commands the test lists.
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.test", "GIT_COMMITTER_NAME=a",
			"GIT_COMMITTER_EMAIL=a@example.test", "GIT_AUTHOR_DATE=2026-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

func runPico(t *testing.T, o Oracle, dir string, args ...string) {
	t.Helper()
	result, err := o.runBinary(context.Background(), dir, args...)
	if err != nil || result.ExitCode != 0 {
		t.Fatalf("pico %v exited %d (%v):\n%s%s", args, result.ExitCode, err, result.Stdout, result.Stderr)
	}
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fileExists(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}
