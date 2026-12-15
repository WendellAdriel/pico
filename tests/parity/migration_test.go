package parity

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestComposerInstallsAPicoProject hands a project Pico locked to Composer, then back to Pico. With
// composer-lock on, Composer installs Pico's composer.lock as its own and Pico imports the lock Composer
// changes. With it off, Composer finds no lock and resolves, and Pico keeps installing from pico.lock.
func TestComposerInstallsAPicoProject(t *testing.T) {
	oracle := pinnedOracle(t)
	picoBinary := buildPico(t)
	withUmask022(t)

	for _, composerLock := range []bool{true, false} {
		name := "composer-lock off"
		if composerLock {
			name = "composer-lock on"
		}
		t.Run(name, func(t *testing.T) {
			project := t.TempDir()
			if err := (Case{Dir: filepath.Join("testdata", "fixtures", "app")}).Prepare(project); err != nil {
				t.Fatal(err)
			}
			if composerLock {
				writeTestFile(t, filepath.Join(project, "pico.config.yaml"), "composer-lock: true\n")
			}
			composer := oracle
			composer.Home = t.TempDir()
			pico := Oracle{PHP: picoBinary, Home: t.TempDir()}
			pico.Env = append(slices.Clone(oracle.Env), "PICO_STORE_DIR="+filepath.Join(pico.Home, "store"))
			runPico := func(args ...string) Result {
				t.Helper()
				result, err := pico.runBinary(context.Background(), project, args...)
				if err != nil || result.ExitCode != 0 {
					t.Fatalf("pico %s exited %d (%v):\n%s", strings.Join(args, " "), result.ExitCode, err, result.Stderr)
				}
				return result
			}
			runComposer := func(args ...string) Result {
				t.Helper()
				result := mustRun(t, composer, project, args)
				if result.ExitCode != 0 {
					t.Fatalf("composer %s exited %d:\n%s", strings.Join(args, " "), result.ExitCode, result.Stderr)
				}
				return result
			}

			runPico("update")
			_, err := os.Stat(filepath.Join(project, "composer.lock"))
			if hasLock := err == nil; hasLock != composerLock {
				t.Fatalf("after pico update, composer.lock exists %t, want %t", hasLock, composerLock)
			}
			picoTree := snapshotTree(t, project)
			if err := os.RemoveAll(filepath.Join(project, "vendor")); err != nil {
				t.Fatal(err)
			}

			if !composerLock {
				// Composer has no lock to install, so it resolves and writes one. Pico ignores that
				// composer.lock and installs from pico.lock, which still matches composer.json.
				installed := runComposer("install")
				if !strings.Contains(installed.Stderr, "No composer.lock file present") {
					t.Errorf("composer install did not resolve without a lock:\n%s", installed.Stderr)
				}
				written := readFile(t, project, "composer.lock")
				picoLock := readFile(t, project, "pico.lock")
				runPico("install")
				if got := readFile(t, project, "pico.lock"); string(got) != string(picoLock) {
					t.Errorf("pico install rewrote pico.lock after Composer wrote composer.lock")
				}
				if got := readFile(t, project, "composer.lock"); string(got) != string(written) {
					t.Errorf("pico install changed the composer.lock Composer wrote")
				}
				compareTrees(t, snapshotTree(t, project), withoutComposerLock(snapshotTree(t, project), picoTree))
				return
			}

			// Composer reads Pico's composer.lock as current and installs the same tree from it.
			validated := runComposer("validate", "--no-check-publish")
			if strings.Contains(validated.Stderr, "not up to date") {
				t.Errorf("composer validate calls Pico's composer.lock stale:\n%s", validated.Stderr)
			}
			installed := runComposer("install")
			if !strings.Contains(installed.Stderr, "Installing dependencies from lock file") {
				t.Errorf("composer install did not install from the lock:\n%s", installed.Stderr)
			}
			compareTrees(t, snapshotTree(t, project), picoTree)

			// Composer changes the lock; Pico imports it, installs what it says and leaves it as written.
			runComposer("remove", "--dev", "acme/tool")
			written := readFile(t, project, "composer.lock")
			composerTree := snapshotTree(t, project)
			runPico("install")
			if strings.Contains(string(readFile(t, project, "pico.lock")), "acme/tool") {
				t.Errorf("pico.lock still lists acme/tool after Composer removed it:\n%s", readFile(t, project, "pico.lock"))
			}
			if got := readFile(t, project, "composer.lock"); string(got) != string(written) {
				t.Errorf("pico install changed the composer.lock Composer wrote")
			}
			compareTrees(t, snapshotTree(t, project), composerTree)
		})
	}
}

// withoutComposerLock is want with got's composer.lock, the one file Composer adds to a Pico-only project.
func withoutComposerLock(got, want map[string]string) map[string]string {
	merged := map[string]string{}
	for path, entry := range want {
		merged[path] = entry
	}
	if lock, ok := got["composer.lock"]; ok {
		merged["composer.lock"] = lock
	}
	return merged
}
