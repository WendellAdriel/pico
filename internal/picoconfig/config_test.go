package picoconfig

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadConfigYAML(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, FileName, "# settings\ncomposer-lock: false\nworkspace: [apps/*, packages/*]\n")
	config, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(config.Workspace, []string{"apps/*", "packages/*"}) {
		t.Errorf("workspace %v", config.Workspace)
	}
	if config.ComposerLock == nil || *config.ComposerLock {
		t.Error("an explicit composer-lock: false was ignored")
	}

	for content, wantInError := range map[string]string{
		"composer-lock: true\ncomposer-lok: true\n":    "line 2",
		"composer-lock: yes please\n":                  "composer-lock",
		"workspace: apps/*\n":                          "workspace",
		"workspace: [apps/*, 3]\n":                     "workspace",
		"composer-lock: true\ncomposer-lock: false\n":  "line 2",
		"composer-lock: true\n>>>>>>> branch\n":        FileName,
		"- composer-lock\n":                            FileName,
		"composer-lock: &on true\nworkspace: *on\n":    FileName,
		"composer-lock: !!bool true\n":                 FileName,
		"composer-lock: true\n---\ncomposer-lock: 1\n": FileName,
	} {
		write(t, dir, FileName, content)
		if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), wantInError) {
			t.Errorf("%q: error %v, want one naming %q", content, err, wantInError)
		}
	}
}

// The created file sets the decided value and lists every other setting commented out with its default.
func TestCreatedConfigComments(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		dir := t.TempDir()
		if err := RecordComposerLock(dir, enabled); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(filepath.Join(dir, FileName))
		text := string(data)
		if !strings.Contains(text, "\n# workspace: []\n") || !strings.HasPrefix(text, "# ") {
			t.Errorf("created file lacks the commented settings:\n%s", text)
		}
		config, err := Load(dir)
		if err != nil || config.ComposerLock == nil || *config.ComposerLock != enabled || config.Workspace != nil {
			t.Errorf("created file loads as %+v, %v", config, err)
		}
		if err := RecordComposerLock(dir, !enabled); err != nil {
			t.Fatal(err)
		}
		if again, _ := os.ReadFile(filepath.Join(dir, FileName)); string(again) != text {
			t.Error("recording again changed a setting that was already set")
		}
	}
}

// A file without composer-lock gets the setting added, and keeps the user's lines.
func TestRecordComposerLockKeepsTheFile(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, FileName, "# mine\nworkspace: [apps/*]")
	if err := RecordComposerLock(dir, true); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, FileName))
	if string(data) != "# mine\nworkspace: [apps/*]\ncomposer-lock: true\n" {
		t.Errorf("got\n%s", data)
	}
}
