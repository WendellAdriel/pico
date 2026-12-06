package globalconfig

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// authJSON is a global auth.json as Composer writes it: an empty object for each setting it knows.
const authJSON = `{
    "bitbucket-oauth": {},
    "github-oauth": {
        "github.com": "ghp_abcdef123456"
    },
    "gitlab-oauth": {},
    "gitlab-token": {},
    "http-basic": {
        "repo.example.org": {
            "username": "deploy",
            "password": "0123"
        }
    },
    "bearer": {},
    "forgejo-token": {}
}
`

// Convert adds auth.yaml once config.yaml exists, when an auth.json appears, and converting back gives
// the same credentials.
func TestConvertWritesAuthYAML(t *testing.T) {
	home, store := t.TempDir(), t.TempDir()
	if created, err := Convert(home, store); err != nil || len(created) != 1 || created[0].Name != FileName {
		t.Fatalf("without auth.json: %v, %v", created, err)
	}
	writeFile(t, filepath.Join(home, "auth.json"), authJSON)
	created, err := Convert(home, store)
	if err != nil || len(created) != 1 || created[0].Name != AuthFileName {
		t.Fatalf("created %v, %v", created, err)
	}
	want := "# Global credentials. Pico writes auth.json from this file.\n" +
		"github.com:\n  github-token: ghp_abcdef123456\nrepo.example.org:\n  username: deploy\n  password: \"0123\"\n"
	yamlPath := filepath.Join(home, AuthFileName)
	if got := readFile(t, yamlPath); string(created[0].Data) != want || got != want {
		t.Errorf("auth.yaml:\n%s\nwant:\n%s", got, want)
	}
	for _, path := range []string{yamlPath, filepath.Join(home, "auth.json")} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", path, info.Mode(), err)
		}
	}
	if !sameAuth([]byte(authJSON), []byte(readFile(t, filepath.Join(home, "auth.json")))) {
		t.Errorf("auth.json changed its credentials:\n%s", readFile(t, filepath.Join(home, "auth.json")))
	}
	if _, err := Convert(home, store); !errors.Is(err, ErrNothingToConvert) {
		t.Errorf("a third Convert: %v", err)
	}
}

// An edit to auth.yaml reaches auth.json. A host Composer adds to auth.json is merged back, with
// auth.yaml's comments kept, and auth.json stays private.
func TestSyncAuthBothWays(t *testing.T) {
	home, store := t.TempDir(), t.TempDir()
	jsonPath, yamlPath := filepath.Join(home, "auth.json"), filepath.Join(home, AuthFileName)
	writeFile(t, jsonPath, authJSON)
	if _, err := Convert(home, store); err != nil {
		t.Fatal(err)
	}
	writeFile(t, yamlPath, strings.Replace(readFile(t, yamlPath), "github.com:", "# The CI token\ngithub.com:", 1)+
		"gitlab.example.org:\n  gitlab-token: glpat-1\n")
	if hosts, err := SyncAuth(home, store); err != nil || len(hosts) != 0 {
		t.Fatalf("hosts %v, %v", hosts, err)
	}
	if got := readFile(t, jsonPath); !strings.Contains(got, `"gitlab.example.org": "glpat-1"`) {
		t.Fatalf("auth.json misses the edit:\n%s", got)
	}

	// composer config -g bearer.api.example.org abc, which also rewrites the file with a looser mode.
	writeFile(t, jsonPath, strings.Replace(readFile(t, jsonPath), `"http-basic"`, `"bearer": {"api.example.org": "abc"}, "http-basic"`, 1))
	if err := os.Chmod(jsonPath, 0o644); err != nil {
		t.Fatal(err)
	}
	hosts, err := SyncAuth(home, store)
	if err != nil || !slices.Equal(hosts, []string{"api.example.org"}) {
		t.Fatalf("hosts %v, %v", hosts, err)
	}
	got := readFile(t, yamlPath)
	for _, want := range []string{"# The CI token\ngithub.com:", "api.example.org:\n  bearer: abc", "gitlab.example.org:"} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in auth.yaml:\n%s", want, got)
		}
	}
	if info, _ := os.Stat(jsonPath); info.Mode().Perm() != 0o600 {
		t.Errorf("auth.json mode %v", info.Mode())
	}
	if hosts, err := SyncAuth(home, store); err != nil || len(hosts) != 0 {
		t.Errorf("a second SyncAuth merged %v, %v", hosts, err)
	}

	// A looser mode alone, with the same bytes, is tightened too.
	if err := os.Chmod(jsonPath, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SyncAuth(home, store); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(jsonPath); info.Mode().Perm() != 0o600 {
		t.Errorf("auth.json mode %v after chmod 644", info.Mode())
	}
}

// A broken auth.yaml is an error naming the file, and auth.json stays as it is.
func TestSyncAuthLeavesAuthJSONWhenAuthYAMLIsBroken(t *testing.T) {
	home, store := t.TempDir(), t.TempDir()
	jsonPath := filepath.Join(home, "auth.json")
	writeFile(t, jsonPath, authJSON)
	if _, err := Convert(home, store); err != nil {
		t.Fatal(err)
	}
	before := readFile(t, jsonPath)
	writeFile(t, filepath.Join(home, AuthFileName), "repo.example.org:\n  username: deploy\n")
	if _, err := SyncAuth(home, store); err == nil || !strings.Contains(err.Error(), AuthFileName) {
		t.Errorf("want an error naming auth.yaml, got %v", err)
	}
	if readFile(t, jsonPath) != before {
		t.Error("a broken auth.yaml changed auth.json")
	}
}

// An auth.json auth.yaml cannot hold stays the source: Convert still writes config.yaml, and returns the
// reason beside it.
func TestConvertKeepsAuthJSONItCannotHold(t *testing.T) {
	home, store := t.TempDir(), t.TempDir()
	jsonPath := filepath.Join(home, "auth.json")
	authData := `{"github-oauth": {"github.com": "t"}, "gitlab-domains": ["g.example.org"]}`
	writeFile(t, filepath.Join(home, "config.json"), `{"config": {"sort-packages": true}}`)
	writeFile(t, jsonPath, authData)
	created, err := Convert(home, store)
	var skipped *JSONError
	if len(created) != 1 || created[0].Name != FileName || !errors.As(err, &skipped) || skipped.File != "auth.json" ||
		!strings.Contains(err.Error(), "gitlab-domains") {
		t.Fatalf("created %v, %v", created, err)
	}
	if _, err := os.Stat(filepath.Join(home, AuthFileName)); !errors.Is(err, os.ErrNotExist) || readFile(t, jsonPath) != authData {
		t.Errorf("auth.yaml written or auth.json changed: %v", err)
	}
}

// When auth.json changes outside Pico into something auth.yaml cannot hold, SyncAuth says so and leaves
// both files as they are.
func TestSyncAuthLeavesBothFilesWhenAuthJSONCannotBeHeld(t *testing.T) {
	home, store := t.TempDir(), t.TempDir()
	jsonPath, yamlPath := filepath.Join(home, "auth.json"), filepath.Join(home, AuthFileName)
	writeFile(t, jsonPath, authJSON)
	if _, err := Convert(home, store); err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(readFile(t, jsonPath), `"0123"`, `null`, 1)
	writeFile(t, jsonPath, edited)
	yaml := readFile(t, yamlPath)
	var outside *JSONError
	if _, err := SyncAuth(home, store); !errors.As(err, &outside) || outside.File != "auth.json" {
		t.Fatalf("want a *JSONError for auth.json, got %v", err)
	}
	if readFile(t, jsonPath) != edited || readFile(t, yamlPath) != yaml {
		t.Error("SyncAuth changed a file")
	}
}

// Without a record under data-dir, auth.yaml wins for the hosts it has, and a token only auth.json has
// is merged in rather than lost.
func TestSyncAuthWithoutRecordKeepsHostsOnlyAuthJSONHas(t *testing.T) {
	home := t.TempDir()
	jsonPath, yamlPath := filepath.Join(home, "auth.json"), filepath.Join(home, AuthFileName)
	writeFile(t, jsonPath, authJSON)
	if _, err := Convert(home, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	writeFile(t, jsonPath, strings.Replace(readFile(t, jsonPath), `"github.com": "ghp_abcdef123456"`,
		`"github.com": "ghp_changed", "gh.example.org": "ghp_fetched"`, 1))
	hosts, err := SyncAuth(home, t.TempDir())
	if err != nil || !slices.Equal(hosts, []string{"gh.example.org"}) {
		t.Fatalf("hosts %v, %v", hosts, err)
	}
	for path, want := range map[string]string{yamlPath: "gh.example.org:\n  github-token: ghp_fetched", jsonPath: `"github.com": "ghp_abcdef123456"`} {
		if got := readFile(t, path); !strings.Contains(got, want) || strings.Contains(got, "ghp_changed") {
			t.Errorf("want %q and not ghp_changed in %s:\n%s", want, path, got)
		}
	}
	if !strings.Contains(readFile(t, jsonPath), `"gh.example.org": "ghp_fetched"`) {
		t.Errorf("auth.json lost the fetched token:\n%s", readFile(t, jsonPath))
	}
}
