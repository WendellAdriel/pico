package parity

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/archive"
	"github.com/WendellAdriel/pico/internal/cli"
)

// compareOutput compares one stream of Pico's output with Composer's, each project's folder replaced.
// Composer's stderr lines are in Pico's wording, as Pico words its messages; stdout is data, such as the
// composer platform package, that Pico prints unchanged.
func compareOutput(t *testing.T, stream, got, picoProject, want, composerProject string) {
	t.Helper()
	got = strings.ReplaceAll(got, picoProject, "PROJECT")
	lines := strings.Split(strings.ReplaceAll(want, composerProject, "PROJECT"), "\n")
	for i, line := range lines {
		if stream == "stderr" {
			lines[i] = cli.PicoWording(line)
		}
	}
	if want = strings.Join(lines, "\n"); got != want {
		t.Errorf("%s differs:\n pico:\n%s\n composer:\n%s", stream, got, want)
	}
}

// picoOnlyPaths are the files Pico writes and Composer does not (decision 0002), in the project or in a
// project create-project made in one of its folders.
var picoOnlyPaths = []string{"pico.lock", "pico.config.yaml", "vendor/.pico"}

// picoOnly reports whether rel is one of picoOnlyPaths, at the root or one folder down.
func picoOnly(rel string) bool {
	_, nested, _ := strings.Cut(rel, "/")
	return slices.Contains(picoOnlyPaths, rel) || slices.Contains(picoOnlyPaths, nested)
}

// TestCommandsMatchComposer runs each case marked "pico" with Composer and with Pico in two copies of the
// project. Both must exit the same way and leave the same project tree, apart from Pico's own files.
func TestCommandsMatchComposer(t *testing.T) {
	oracle := pinnedOracle(t)
	pico := buildPico(t)
	withUmask022(t)
	cases, err := LoadCases(filepath.Join("testdata", "cases"))
	if err != nil {
		t.Fatal(err)
	}
	ran := 0
	for _, c := range cases {
		if !c.Pico {
			continue
		}
		ran++
		t.Run(c.ID, func(t *testing.T) {
			composerProject, picoProject := t.TempDir(), t.TempDir()
			for _, project := range []string{composerProject, picoProject} {
				if err := c.Prepare(project); err != nil {
					t.Fatal(err)
				}
			}
			composerOracle := oracle
			composerOracle.Home = t.TempDir()
			picoOracle := Oracle{PHP: pico, Home: t.TempDir(), Env: oracle.Env}
			picoOracle.Env = append(picoOracle.Env, "PICO_STORE_DIR="+filepath.Join(picoOracle.Home, "store"))
			for _, args := range c.Setup {
				setup := composerOracle
				setup.Home = t.TempDir()
				for _, project := range []string{composerProject, picoProject} {
					if result := mustRun(t, setup, project, args); result.ExitCode != 0 {
						t.Fatalf("setup %v exited %d:\n%s", args, result.ExitCode, result.Stderr)
					}
				}
			}

			composerOracle.Env = withCaseEnv(composerOracle.Env, c.Env, composerProject)
			picoOracle.Env = withCaseEnv(picoOracle.Env, c.Env, picoProject)

			for _, args := range c.Before {
				if result := mustRun(t, composerOracle, composerProject, args); result.ExitCode != 0 {
					t.Fatalf("composer %v exited %d:\n%s", args, result.ExitCode, result.Stderr)
				}
				result, err := picoOracle.runBinary(context.Background(), picoProject, args...)
				if err != nil || result.ExitCode != 0 {
					t.Fatalf("pico %v exited %d (%v):\n%s", args, result.ExitCode, err, result.Stderr)
				}
			}
			for _, project := range []string{composerProject, picoProject} {
				if err := c.RemovePaths(project); err != nil {
					t.Fatal(err)
				}
			}
			composerOracle.Stdin, picoOracle.Stdin = c.Stdin, c.Stdin
			want := mustRun(t, composerOracle, composerProject, c.Run)
			got, err := picoOracle.runBinary(context.Background(), picoProject, c.Run...)
			if err != nil {
				t.Fatal(err)
			}
			for _, problem := range c.Expect.Check(got, picoProject, false) {
				t.Error(problem)
			}
			if got.ExitCode != want.ExitCode {
				t.Errorf("exit code %d, Composer %d", got.ExitCode, want.ExitCode)
			}
			compareTrees(t, snapshotTree(t, picoProject), snapshotTree(t, composerProject))
			if c.CompareOutput {
				compareOutput(t, "stdout", got.Stdout, picoProject, want.Stdout, composerProject)
				compareOutput(t, "stderr", got.Stderr, picoProject, want.Stderr, composerProject)
			}
			if t.Failed() {
				t.Logf("pico %s:\n%s%s", strings.Join(c.Run, " "), got.Stdout, got.Stderr)
				t.Logf("composer %s:\n%s%s", strings.Join(c.Run, " "), want.Stdout, want.Stderr)
			}
		})
	}
	if ran == 0 {
		t.Fatal(`no case is marked "pico"`)
	}
}

// snapshotTree describes every path in a project by its type, mode and content, leaving out Pico's files.
func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator)))
		if path == root {
			return nil
		}
		if picoOnly(rel) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			tree[rel] = "link " + filepath.ToSlash(target)
		case entry.IsDir():
			tree[rel] = "dir"
		case archiveKind(rel) != "":
			// An archive's bytes depend on the writer (PharData or Pico), so its entries are compared.
			tree[rel] = fmt.Sprintf("%o archive %v", info.Mode().Perm(), archiveEntries(t, path, archiveKind(rel)))
		default:
			content, err := os.ReadFile(path) // #nosec G304 G122 -- a test project.
			if err != nil {
				return err
			}
			if rel == "vendor/composer/autoload_real.php" {
				content = randomApcuPrefix.ReplaceAll(content, []byte("setApcuPrefix('<random>')"))
			}
			tree[rel] = fmt.Sprintf("%o %s", info.Mode().Perm(), content)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// randomApcuPrefix is the prefix the autoloader generator picks with bin2hex(random_bytes(10)) when
// none is given, which differs on every run.
var randomApcuPrefix = regexp.MustCompile(`setApcuPrefix\('[0-9a-f]{20}'\)`)

// archiveKind is the extraction type of an archive the archive command writes, or "" for another file.
func archiveKind(name string) string {
	switch {
	case strings.HasSuffix(name, ".zip"):
		return "zip"
	case strings.HasSuffix(name, ".tar"), strings.HasSuffix(name, ".tar.gz"), strings.HasSuffix(name, ".tar.bz2"):
		return "tar"
	}
	return ""
}

// archiveEntries extracts an archive and describes what it holds as snapshotTree does.
func archiveEntries(t *testing.T, path, kind string) map[string]string {
	t.Helper()
	dir := t.TempDir()
	if err := archive.Extract(context.Background(), archive.Request{Package: "archive", Type: kind, File: path, Dir: dir, Limits: archive.DefaultLimits}); err != nil {
		return map[string]string{"error": err.Error()}
	}
	return snapshotTree(t, dir)
}

func compareTrees(t *testing.T, got, want map[string]string) {
	t.Helper()
	paths := make([]string, 0, len(want))
	for path := range want {
		paths = append(paths, path)
	}
	for path := range got {
		if _, ok := want[path]; !ok {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	for _, path := range paths {
		g, inPico := got[path]
		w, inComposer := want[path]
		switch {
		case !inPico:
			t.Errorf("%s is missing", path)
		case !inComposer:
			t.Errorf("%s exists only in Pico's project", path)
		case g != w:
			t.Errorf("%s differs\n pico:     %.4000q\n composer: %.4000q", path, g, w)
		}
	}
}

// TestRebuiltComposerLockMatchesComposer deletes the composer.lock Composer wrote and lets Pico rebuild it
// from pico.lock and the registry metadata (Phase 9 kickoff decision 3). The result must be the same file.
func TestRebuiltComposerLockMatchesComposer(t *testing.T) {
	oracle := pinnedOracle(t)
	pico := buildPico(t)
	withUmask022(t)
	project := t.TempDir()
	if err := (Case{Dir: filepath.Join("testdata", "fixtures", "app")}).Prepare(project); err != nil {
		t.Fatal(err)
	}
	composer := oracle
	composer.Home = t.TempDir()
	if result := mustRun(t, composer, project, []string{"update", "--no-install"}); result.ExitCode != 0 {
		t.Fatalf("composer update exited %d:\n%s", result.ExitCode, result.Stderr)
	}
	picoOracle := Oracle{PHP: pico, Home: t.TempDir(), Env: oracle.Env}
	picoOracle.Env = append(picoOracle.Env, "PICO_STORE_DIR="+filepath.Join(picoOracle.Home, "store"))
	install := func() {
		t.Helper()
		result, err := picoOracle.runBinary(context.Background(), project, "install")
		if err != nil || result.ExitCode != 0 {
			t.Fatalf("pico install exited %d (%v):\n%s", result.ExitCode, err, result.Stderr)
		}
	}
	install()
	want := snapshotTree(t, project)
	for _, path := range []string{"composer.lock", "vendor"} {
		if err := os.RemoveAll(filepath.Join(project, path)); err != nil {
			t.Fatal(err)
		}
	}
	install()
	compareTrees(t, snapshotTree(t, project), want)
}
