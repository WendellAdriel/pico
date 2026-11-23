package parity

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/lock"
)

// pico init -n writes pico.yaml and a composer.json with the data and content hash Composer's init -n
// writes for the same options.
func TestInitStartsANewProjectLikeComposer(t *testing.T) {
	oracle := pinnedOracle(t)
	pico := Oracle{PHP: buildPico(t), Home: t.TempDir(), Env: oracle.Env}
	cases := [][]string{
		{"--name", "acme/app", "--author", "Jane Doe <jane@example.com>", "--require", "acme/lib:^1.0"},
		{"--name", "acme/app", "--author", "Jane Doe", "--description", "An app", "--type", "project", "--homepage", "https://x.test",
			"--require-dev", "acme/t:^2", "--stability", "dev", "--license", "MIT", "--repository", "https://repo.test", "--autoload", "src/"},
		{"--name", "acme/my_cool-app", "--author", "Jane Doe <jane@example.com>", "--autoload", "lib/", "--repository", `{"type":"vcs","url":"https://g.test/x"}`},
		{"--name", "Bad/Name"},
		{"--name", "acme/app", "--require", "acme/lib"},
	}
	for _, options := range cases {
		args := append([]string{"init", "-n"}, options...)
		composerDir, picoDir := t.TempDir(), t.TempDir()
		composer := oracle
		composer.Home = t.TempDir()
		want := mustRun(t, composer, composerDir, args)
		got, err := pico.runBinary(context.Background(), picoDir, args...)
		if err != nil {
			t.Fatal(err)
		}
		if got.ExitCode != want.ExitCode {
			t.Errorf("%v: exit %d, Composer %d\n%s", options, got.ExitCode, want.ExitCode, got.Stderr)
			continue
		}
		if want.ExitCode != 0 {
			continue
		}
		wantJSON, gotJSON := readFile(t, composerDir, "composer.json"), readFile(t, picoDir, "composer.json")
		var a, b any
		_ = json.Unmarshal(wantJSON, &a)
		_ = json.Unmarshal(gotJSON, &b)
		if !reflect.DeepEqual(a, b) {
			t.Errorf("%v:\n got %s\nwant %s", options, gotJSON, wantJSON)
		}
		hashA, _ := lock.ContentHash(wantJSON)
		hashB, _ := lock.ContentHash(gotJSON)
		if hashA != hashB {
			t.Errorf("%v: content hash %s, Composer %s", options, hashB, hashA)
		}
		if _, err := os.Stat(filepath.Join(picoDir, "pico.yaml")); err != nil {
			t.Errorf("%v: no pico.yaml", options)
		}
	}
}

// After pico init, Composer reads the generated composer.json as it read the original: validate passes,
// and the lock it resolves has the same content hash.
func TestComposerReadsTheGeneratedManifest(t *testing.T) {
	oracle := pinnedOracle(t)
	pico := Oracle{PHP: buildPico(t), Home: t.TempDir(), Env: oracle.Env}
	withUmask022(t)
	hashes := map[bool]string{}
	for _, converted := range []bool{false, true} {
		project := t.TempDir()
		if err := (Case{Dir: filepath.Join("testdata", "fixtures", "app")}).Prepare(project); err != nil {
			t.Fatal(err)
		}
		if converted {
			if result, err := pico.runBinary(context.Background(), project, "init"); err != nil || result.ExitCode != 0 {
				t.Fatalf("pico init exited %d (%v):\n%s", result.ExitCode, err, result.Stderr)
			}
			if !strings.Contains(string(readFile(t, project, "pico.yaml")), "dependencies:") {
				t.Fatalf("pico.yaml:\n%s", readFile(t, project, "pico.yaml"))
			}
		}
		composer := oracle
		composer.Home = t.TempDir()
		if result := mustRun(t, composer, project, []string{"validate", "--no-check-publish", "--no-check-lock"}); result.ExitCode != 0 {
			t.Errorf("composer validate (converted %t) exited %d:\n%s", converted, result.ExitCode, result.Stderr)
		}
		if result := mustRun(t, composer, project, []string{"update", "--no-install"}); result.ExitCode != 0 {
			t.Fatalf("composer update (converted %t) exited %d:\n%s", converted, result.ExitCode, result.Stderr)
		}
		var locked struct {
			ContentHash string `json:"content-hash"`
		}
		_ = json.Unmarshal(readFile(t, project, "composer.lock"), &locked)
		hashes[converted] = locked.ContentHash
	}
	if hashes[false] == "" || hashes[false] != hashes[true] {
		t.Errorf("content hashes: original %q, generated %q", hashes[false], hashes[true])
	}
}

func readFile(t *testing.T, dir, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name)) // #nosec G304 -- the test's own directory.
	if err != nil {
		t.Fatal(err)
	}
	return data
}
