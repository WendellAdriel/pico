package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestConfigEditorOpensTheConfigOrAuthFile(t *testing.T) {
	project := t.TempDir()
	t.Chdir(project)
	if err := os.WriteFile("composer.json", []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tools := t.TempDir()
	opened := filepath.Join(tools, "opened")
	editor := filepath.Join(tools, "my editor")
	script := "#!/bin/sh\necho \"$1\" >> '" + opened + "'\n"
	if runtime.GOOS == "windows" {
		editor += ".bat"
		script = "@echo %~1>> \"" + opened + "\"\r\n"
	}
	if err := os.WriteFile(editor, []byte(script), 0o755); err != nil { // #nosec G306 -- an executable test script.
		t.Fatal(err)
	}
	for _, args := range [][]string{{"config", "--editor"}, {"config", "-e", "--auth"}} {
		if r := runApp(t, args, withEnv("EDITOR", editor)); r.code != 0 {
			t.Fatalf("%v: code %d, stderr %q", args, r.code, r.stderr)
		}
	}
	data, err := os.ReadFile(opened)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(data)); len(got) != 2 || got[0] != "./composer.json" || got[1] != "./auth.json" {
		t.Errorf("opened %q", got)
	}
}

// configProject makes a project with a setting, a repository and credentials, and returns the global home.
func configProject(t *testing.T) string {
	t.Helper()
	t.Chdir(t.TempDir())
	files := map[string]string{
		"composer.json": `{"name": "acme/app", "config": {"sort-packages": true}, "repositories": {"internal": {"type": "composer", "url": "https://repo.example.org"}}}`,
		"auth.json":     `{"http-basic": {"repo.example.org": {"username": "deploy", "password": "hunter2-secret"}}, "github-oauth": {"github.com": "ghp_abcdef123456"}}`,
	}
	for name, content := range files {
		if err := os.WriteFile(name, []byte(content+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return t.TempDir()
}

func TestConfigListInATerminalGroupsSettingsAndMasksSecrets(t *testing.T) {
	home := configProject(t)
	r := runApp(t, []string{"config", "--list", "--ansi"}, withEnv("COMPOSER_HOME", home), withEnv("COLUMNS", "120"))
	if r.code != 0 {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	out := ansi.Strip(r.stdout)
	for _, want := range []string{"Paths", "Install", "Auth", "Repositories", "vendor-dir", "default", "deploy", "•"} {
		if !strings.Contains(out, want) {
			t.Errorf("list lacks %q:\n%s", want, out)
		}
	}
	if !regexp.MustCompile(`sort-packages\s+true\s+.*\./composer\.json`).MatchString(out) {
		t.Errorf("sort-packages row lacks its value and source:\n%s", out)
	}
	if !regexp.MustCompile(`internal\s+composer\s+https://repo\.example\.org`).MatchString(out) {
		t.Errorf("repository row lacks its type and URL:\n%s", out)
	}
	for _, secret := range []string{"hunter2-secret", "ghp_abcdef123456"} {
		if strings.Contains(out, secret) {
			t.Errorf("list shows the secret %q:\n%s", secret, out)
		}
	}
	if strings.Contains(out, "[sort-packages]") {
		t.Errorf("terminal list uses Composer's lines:\n%s", out)
	}
}

func TestConfigListPipedKeepsComposerLines(t *testing.T) {
	home := configProject(t)
	r := runApp(t, []string{"config", "--list"}, withEnv("COMPOSER_HOME", home))
	if r.code != 0 || !strings.Contains(r.stdout, "[sort-packages] true\n") || strings.Contains(r.stdout, "╭") {
		t.Fatalf("code %d, stdout %q", r.code, r.stdout)
	}
}

func TestConfigShowInATerminal(t *testing.T) {
	home := configProject(t)
	r := runApp(t, []string{"config", "repositories.internal", "--ansi"}, withEnv("COMPOSER_HOME", home))
	if out := ansi.Strip(r.stdout); r.code != 0 || !strings.Contains(out, "{\n    \"type\": \"composer\",") {
		t.Errorf("an object prints as indented JSON: code %d, stdout %q", r.code, out)
	}
	r = runApp(t, []string{"config", "sort-packages", "--source", "--ansi"}, withEnv("COMPOSER_HOME", home))
	if out := ansi.Strip(r.stdout); r.code != 0 || !regexp.MustCompile(`^true\s+from \./composer\.json\n$`).MatchString(out) {
		t.Errorf("source note: code %d, stdout %q", r.code, out)
	}
	r = runApp(t, []string{"config", "vendor-dir", "--ansi"}, withEnv("COMPOSER_HOME", home))
	if out := ansi.Strip(r.stdout); out != "vendor\n" {
		t.Errorf("a single value prints alone: %q", out)
	}
}

func TestConfigWritesConfirmOnStderr(t *testing.T) {
	home := configProject(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"config", "process-timeout", "600"}, "✓ Set process-timeout to 600 in ./composer.json"},
		{[]string{"config", "--unset", "sort-packages"}, "✓ Removed sort-packages from ./composer.json"},
		{[]string{"config", "http-basic.other.example.org", "bot", "s3cr3t-value"}, "✓ Saved credentials for other.example.org in ./auth.json"},
		{[]string{"config", "repositories.mirror", "vcs", "https://git.example.org/x"}, "✓ Added repository mirror (vcs https://git.example.org/x) to ./composer.json"},
		{[]string{"config", "--global", "github-oauth.github.com", "ghp_zzz999"}, "✓ Saved credentials for github.com in " + home + "/auth.json"},
	} {
		r := runApp(t, c.args, withEnv("COMPOSER_HOME", home))
		if r.code != 0 || r.stdout != "" || !strings.Contains(r.stderr, c.want) {
			t.Errorf("%v: code %d, stdout %q, stderr %q, want %q", c.args, r.code, r.stdout, r.stderr, c.want)
		}
		if strings.Contains(r.stderr, "s3cr3t-value") || strings.Contains(r.stderr, "ghp_zzz999") {
			t.Errorf("%v echoed a secret: %q", c.args, r.stderr)
		}
	}
	if r := runApp(t, []string{"-q", "config", "process-timeout", "700"}, withEnv("COMPOSER_HOME", home)); r.code != 0 || r.stderr != "" {
		t.Errorf("-q still confirms: code %d, stderr %q", r.code, r.stderr)
	}
}
