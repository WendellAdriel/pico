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

// pico php pin writes php and php-set over the old values and keeps the comments; a pin without a set
// drops php-set, and --unset removes both.
func TestSetPHPKeepsTheFile(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, FileName, "# mine\ncomposer-lock: true\n# php: \"8.4\"\nphp: 8.3 # old\nworkspace: [apps/*]")
	if err := SetPHP(dir, "8.10", "bulk"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, FileName))
	want := "# mine\ncomposer-lock: true\n# php: \"8.4\"\nphp: \"8.10\"\nworkspace: [apps/*]\nphp-set: bulk\n"
	if string(data) != want {
		t.Fatalf("pinned file:\n%s\nwant:\n%s", data, want)
	}
	config, err := Load(dir)
	if err != nil || config.PHP != "8.10" || config.PHPSet != "bulk" {
		t.Errorf("pinned file loads as %+v, %v", config, err)
	}
	if err := SetPHP(dir, "8.4", ""); err != nil {
		t.Fatal(err)
	}
	if config, _ := Load(dir); config.PHP != "8.4" || config.PHPSet != "" {
		t.Errorf("pinning without a set kept the old set: %+v", config)
	}
	if err := SetPHP(dir, "", ""); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(dir, FileName))
	if want := "# mine\ncomposer-lock: true\n# php: \"8.4\"\nworkspace: [apps/*]\n"; string(data) != want {
		t.Errorf("unpinned file:\n%s\nwant:\n%s", data, want)
	}
	write(t, dir, FileName, "php: 8.10\n")
	if config, err := Load(dir); err != nil || config.PHP != "8.10" {
		t.Errorf("unquoted php: 8.10 loads as %q, %v", config.PHP, err)
	}
	// A layout SetPHP does not edit, such as a value on the next line, is refused and left as it was.
	for _, layout := range []string{"  php: 8.3\n", "php-set:\n  bulk\n", "php: >-\n  8.3\n"} {
		write(t, dir, FileName, layout)
		if err := SetPHP(dir, "8.4", "common"); err == nil {
			t.Errorf("%q: SetPHP wrote a file it could not read back", layout)
		}
		if data, _ := os.ReadFile(filepath.Join(dir, FileName)); string(data) != layout {
			t.Errorf("%q: SetPHP changed the file to %q", layout, data)
		}
	}
	for _, bad := range []string{"php: latest\n", "php: [8.4]\n", "php-set: 3\n"} {
		write(t, dir, FileName, bad)
		if _, err := Load(dir); err == nil {
			t.Errorf("%q loads", bad)
		}
	}
}
