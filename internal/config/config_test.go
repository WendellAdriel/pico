package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadConfigReadsPicoJSON(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "pico.json", `{"workspace": {"members": ["apps/*", "packages/*"]}, "lock": {"composer-lock": false}}`)
	config, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(config.Workspace.Members, []string{"apps/*", "packages/*"}) {
		t.Errorf("members %v", config.Workspace.Members)
	}
	write(t, dir, "composer.lock", "{}")
	if config.WritesComposerLock(dir) {
		t.Error("an explicit composer-lock: false was ignored")
	}
}

func TestLoadConfigRejectsWhatItCannotTrust(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "pico.json", `{"lock": {"composer-lok": true}}`)
	if _, err := LoadConfig(dir); err == nil {
		t.Error("a misspelled key was accepted")
	}
	write(t, dir, "pico.json", "{}\n>>>>>>> branch\n")
	if _, err := LoadConfig(dir); err == nil {
		t.Error("data after the JSON object was accepted")
	}
}

func TestComposerLockDefaultFollowsTheProject(t *testing.T) {
	dir := t.TempDir()
	config, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if config.WritesComposerLock(dir) {
		t.Error("a new project without composer.lock should not get one by default")
	}
	write(t, dir, "composer.lock", "{}")
	if !config.WritesComposerLock(dir) {
		t.Error("a project with composer.lock should keep it by default")
	}
}
