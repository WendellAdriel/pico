package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/ui"
)

// inProject runs Pico in sub, a directory without composer.json below a project in a fresh home. The
// returned pointer holds the directory Pico changed to.
func inProject(t *testing.T, globalConfig string) (runOption, *string) {
	t.Helper()
	home := t.TempDir()
	project := filepath.Join(home, "project")
	sub := filepath.Join(project, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "composer.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	composerHome := filepath.Join(home, ".composer")
	if globalConfig != "" {
		if err := os.MkdirAll(composerHome, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(composerHome, "config.json"), []byte(globalConfig), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cwd := sub
	return func(e *Env, vars map[string]string) {
		vars["HOME"], vars["COMPOSER_HOME"] = home, composerHome
		e.Getwd = func() (string, error) { return cwd, nil }
		e.Chdir = func(dir string) error {
			cwd = dir
			return nil
		}
		// Relative paths resolve against the directory Pico changed to.
		e.Stat = func(name string) (os.FileInfo, error) {
			if !filepath.IsAbs(name) {
				name = filepath.Join(cwd, name)
			}
			return os.Stat(name)
		}
	}, &cwd
}

func TestParentComposerJSONNeedsConsentWithoutInteraction(t *testing.T) {
	option, cwd := inProject(t, "")
	r := runApp(t, []string{"validate", "-n"}, option)
	project := filepath.Dir(*cwd)
	if filepath.Base(*cwd) != "sub" {
		t.Errorf("changed directory to %s", *cwd)
	}
	want := "No composer.json in current directory, to use the one at " + project + " run interactively or set config.use-parent-dir to true"
	if !strings.Contains(r.stderr, want) {
		t.Errorf("stderr %q", r.stderr)
	}
	option, _ = inProject(t, "")
	r = runApp(t, []string{"validate", "-n"}, option, withTerminals(), withEnv("TERM", "xterm-256color"), withEnv("COLUMNS", "200"))
	if !strings.Contains(ansi.Strip(r.stderr), "No project here. Found one in ") {
		t.Errorf("terminal stderr %q", r.stderr)
	}
}

func TestParentComposerJSONIsUsedWhenConfigured(t *testing.T) {
	option, cwd := inProject(t, `{"config": {"use-parent-dir": true}}`)
	r := runApp(t, []string{"validate"}, option)
	if !strings.Contains(r.stderr, "No composer.json in current directory, changing working directory to ") {
		t.Errorf("stderr %q", r.stderr)
	}
	// The command ran in the project, then Pico went back to where it started.
	if filepath.Base(*cwd) != "sub" {
		t.Errorf("ended in %s", *cwd)
	}
}

func TestParentComposerJSONIsIgnoredWhenDisabledOrNotNeeded(t *testing.T) {
	for _, tc := range []struct {
		config string
		args   []string
	}{
		{`{"config": {"use-parent-dir": false}}`, []string{"validate"}},
		{`{"config": {"use-parent-dir": true}}`, []string{"list"}},
		{`{"config": {"use-parent-dir": true}}`, []string{"validate", "--help"}},
		{`{"config": {"use-parent-dir": true}}`, []string{"config", "--file", "x.json"}},
		{`{"config": {"use-parent-dir": true}}`, []string{"-d", ".", "validate"}},
	} {
		option, _ := inProject(t, tc.config)
		r := runApp(t, tc.args, option)
		if strings.Contains(r.stderr, "No composer.json in current directory") {
			t.Errorf("%v: stderr %q", tc.args, r.stderr)
		}
	}
}

// asRoot makes Pico believe it runs as root and records the sudo commands it would run.
func asRoot(t *testing.T) *[]string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Composer skips the root checks on Windows")
	}
	var ran []string
	previousRoot, previousRun := isRoot, runQuietly
	isRoot = func() bool { return true }
	runQuietly = func(name string, args ...string) {
		ran = append(ran, strings.Join(append([]string{name}, args...), " "))
	}
	t.Cleanup(func() { isRoot, runQuietly = previousRoot, previousRun })
	return &ran
}

func TestRootAbortsListWithoutInteraction(t *testing.T) {
	if isDocker() {
		t.Skip("Composer skips the root checks in containers")
	}
	ran := asRoot(t)
	r := runApp(t, []string{"list", "--raw"}, withEnv("SUDO_UID", "1000"))
	if r.code != 1 || r.stdout != "" {
		t.Errorf("code %d, stdout %q", r.code, r.stdout)
	}
	for _, want := range []string{"Running Pico as root/super user is unsafe", "Stopped: plugins must not load as root"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr %q lacks %q", r.stderr, want)
		}
	}
	if strings.Join(*ran, "; ") != "sudo -u #1000 sudo -K; sudo -K" {
		t.Errorf("ran %q", *ran)
	}
}

func TestRootWarnsAndDisablesPluginsWithoutInteraction(t *testing.T) {
	if isDocker() {
		t.Skip("Composer skips the root checks in containers")
	}
	asRoot(t)
	r := runApp(t, []string{"--no-plugins", "list", "--raw"})
	if r.code != 0 || !strings.Contains(r.stderr, "Running Pico as root/super user is unsafe") {
		t.Errorf("code %d, stderr %q", r.code, r.stderr)
	}
	r = runApp(t, []string{"config", "--list"})
	if !strings.Contains(r.stderr, "Plugins are disabled in this non-interactive root session") || !strings.Contains(r.stderr, "Running Pico as root/super user is unsafe") {
		t.Errorf("stderr %q", r.stderr)
	}
}

func TestAllowedSuperuserSkipsRootChecks(t *testing.T) {
	ran := asRoot(t)
	r := runApp(t, []string{"list", "--raw"}, withEnv("COMPOSER_ALLOW_SUPERUSER", "1"))
	if r.code != 0 || strings.Contains(r.stderr, "root") || len(*ran) != 0 {
		t.Errorf("code %d, stderr %q, ran %q", r.code, r.stderr, *ran)
	}
}

func TestProjectFilesNameWhatTheProjectUses(t *testing.T) {
	cases := []struct {
		name     string
		composer string
		files    []string
		want     ui.ProjectFiles
	}{
		{"no project", "", nil, ui.ProjectFiles{Manifest: "pico.yaml", Lock: "pico.lock"}},
		{"composer.json alone", "", []string{"composer.json"}, ui.ProjectFiles{Manifest: "composer.json", Lock: "pico.lock"}},
		{"composer.json with composer.lock", "", []string{"composer.json", "composer.lock"}, ui.ProjectFiles{Manifest: "composer.json", Lock: "composer.lock"}},
		{"pico.yaml alone", "", []string{"pico.yaml"}, ui.ProjectFiles{Manifest: "pico.yaml", Lock: "pico.lock"}},
		{"composer-lock on without composer.lock", "", []string{"pico.yaml", "pico.config.yaml:on"}, ui.ProjectFiles{Manifest: "pico.yaml", Lock: "composer.lock"}},
		{"composer-lock off with composer.lock", "", []string{"pico.yaml", "composer.json", "composer.lock", "pico.config.yaml:off"}, ui.ProjectFiles{Manifest: "pico.yaml", Lock: "pico.lock"}},
		{"COMPOSER=x.json", "x.json", []string{"x.json"}, ui.ProjectFiles{Manifest: "x.json", Lock: "pico.lock"}},
		{"COMPOSER=x.json with x.lock", "x.json", []string{"x.json", "x.lock"}, ui.ProjectFiles{Manifest: "x.json", Lock: "x.lock"}},
		{"COMPOSER=sub/x.json with sub/x.lock", "sub/x.json", []string{"sub/x.json", "sub/x.lock"}, ui.ProjectFiles{Manifest: "x.json", Lock: "x.lock"}},
		{"COMPOSER=x.yaml", "x.yaml", []string{"x.yaml"}, ui.ProjectFiles{Manifest: "x.yaml", Lock: "pico.lock"}},
		{"COMPOSER=x.yaml without a project", "x.yaml", nil, ui.ProjectFiles{Manifest: "x.yaml", Lock: "pico.lock"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			for _, file := range c.files {
				name, setting, _ := strings.Cut(file, ":")
				content := "{}"
				if setting != "" {
					content = "composer-lock: " + map[string]string{"on": "true", "off": "false"}[setting] + "\n"
				}
				if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			env := &Env{Getenv: func(key string) (string, bool) {
				return c.composer, key == "COMPOSER" && c.composer != ""
			}, Getwd: os.Getwd, Stat: os.Stat}
			if got := projectFiles(env); got != c.want {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
		})
	}
}
