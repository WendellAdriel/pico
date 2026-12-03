package repository

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/testvcs"
)

// buildP4Fixture fills a local depot "lib" with two changes and a label on the first.
func buildP4Fixture(t *testing.T, base string, environ []string) {
	t.Helper()
	ws := filepath.Join(base, "ws")
	if err := os.MkdirAll(ws, 0o750); err != nil {
		t.Fatal(err)
	}
	p4 := func(stdin string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "p4", args...) // #nosec G204 -- fixed p4 commands in tests.
		cmd.Dir, cmd.Env = ws, append(environ, "PWD="+ws)
		if stdin != "" {
			cmd.Stdin = stringReader(stdin)
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("p4 %v: %v\n%s", args, err, out)
		}
	}
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(ws, "composer.json"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p4("Depot: lib\nType: local\nMap: lib/...\n", "depot", "-i")
	p4("Client: ws\nRoot: "+ws+"\nView:\n\t//lib/... //ws/...\n", "client", "-i")
	write(`{"name":"acme/p4-lib","description":"v1"}`)
	p4("", "add", "composer.json")
	p4("", "submit", "-d", "one")
	p4("", "tag", "-l", "1.0.0", "//lib/...")
	p4("", "edit", "composer.json")
	write(`{"name":"acme/p4-lib","description":"version two"}`)
	p4("", "submit", "-d", "two")
}

func TestPerforceRepositoryMatchesComposer(t *testing.T) {
	testvcs.Require(t, "p4", "p4d")
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	environ := append(os.Environ(), "HOME="+filepath.Join(base, "home"), "P4USER=t", "P4CLIENT=ws", "P4CONFIG=", "P4TICKETS="+filepath.Join(base, "tickets"), "LC_ALL=C")
	port := testvcs.StartP4d(t, filepath.Join(base, "server"), environ)
	environ = append(environ, "P4PORT="+port)
	buildP4Fixture(t, base, environ)
	repos := []string{
		`{"type":"perforce","url":"` + port + `","depot":"lib","unique_perforce_client_name":"pico"}`,
		`{"type":"vcs","url":"` + port + `","depot":"lib","p4user":"t","unique_perforce_client_name":"pico"}`,
		`{"type":"perforce","url":"rsh:p4d","depot":"lib"}`,
	}
	compareVCS(t, repos, environ, func(prefix string) map[string]any {
		return map[string]any{"home": filepath.Join(base, prefix+"home"), "cache-vcs-dir": filepath.Join(base, prefix+"vcs"),
			"cache-repo-dir": filepath.Join(base, prefix+"repo")}
	})
}

func stringReader(s string) *strings.Reader { return strings.NewReader(s) }
