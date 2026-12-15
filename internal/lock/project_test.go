package lock

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// project copies the api member's composer.json and composer.lock into a temporary project.
func project(t *testing.T) Paths {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"composer.json", "composer.lock"} {
		writeFile(t, filepath.Join(dir, name), readFile(t, filepath.Join(workspace, "apps", "api", name)))
	}
	return ProjectPaths(filepath.Join(dir, "composer.json"), "")
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func load(t *testing.T, paths Paths, frozen bool) *Loaded {
	t.Helper()
	loaded, err := Load(paths, frozen)
	if err != nil {
		t.Fatal(err)
	}
	return loaded
}

func TestProjectPathsFollowComposerFileName(t *testing.T) {
	cases := map[string]string{"composer.json": "composer.lock", "custom.json": "custom.lock", "manifest": "manifest.lock"}
	for composer, want := range cases {
		paths := ProjectPaths(filepath.Join("app", composer), "")
		if paths.ComposerLock != filepath.Join("app", want) || paths.PicoLock != filepath.Join("app", "pico.lock") || paths.PicoConfig != filepath.Join("app", "pico.config.yaml") {
			t.Errorf("%s: %+v", composer, paths)
		}
	}
}

// A YAML file beside the manifest is its source only when COMPOSER selects it, so pico.lock never records
// a composer-json digest for a hand-written x.json.
func TestProjectPathsFindTheYAMLManifestCOMPOSERSelects(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"api.json", "api.yaml", "composer.json", "pico.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct{ file, composer, want string }{
		{"composer.json", "", "pico.yaml"},
		{"composer.json", "composer.json", ""},
		{"api.json", "api.yaml", "api.yaml"},
		{"api.json", "api.json", ""},
	}
	for _, c := range cases {
		want := c.want
		if want != "" {
			want = filepath.Join(dir, want)
		}
		if got := ProjectPaths(filepath.Join(dir, c.file), c.composer).YAML; got != want {
			t.Errorf("COMPOSER=%q, %s: YAML %q, want %q", c.composer, c.file, got, want)
		}
	}
}

func TestLoadImportsComposerLockWithoutWriting(t *testing.T) {
	paths := project(t)
	loaded := load(t, paths, false)
	if loaded.Source != FromComposerLock || !loaded.Imported || loaded.ComposerData == nil || len(loaded.Lock.Packages) == 0 {
		t.Fatalf("loaded %+v", loaded)
	}
	if _, err := os.Stat(paths.PicoLock); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("Load wrote pico.lock")
	}
}

func TestLoadWithoutAnyLockNeedsAnUpdate(t *testing.T) {
	paths := project(t)
	if err := os.Remove(paths.ComposerLock); err != nil {
		t.Fatal(err)
	}
	if loaded := load(t, paths, false); loaded.Source != NeedsUpdate {
		t.Fatalf("source %v", loaded.Source)
	}
	var frozen *FrozenError
	if _, err := Load(paths, true); !errors.As(err, &frozen) {
		t.Fatalf("frozen err = %v", err)
	}
}

func TestSaveWritesComposerLockFirstAndRecordsTheSetting(t *testing.T) {
	paths := project(t)
	loaded := load(t, paths, false)
	composerLock := readFile(t, paths.ComposerLock)
	if err := Save(paths, &loaded.Lock, composerLock); err != nil {
		t.Fatal(err)
	}
	saved, err := ParsePicoLock(readFile(t, paths.PicoLock))
	if err != nil || saved.ComposerLock != TextDigest(composerLock) {
		t.Fatalf("pico.lock %+v, %v", saved, err)
	}
	if got := string(readFile(t, paths.PicoConfig)); !strings.Contains(got, "\ncomposer-lock: true\n") {
		t.Fatalf("pico.config.yaml = %q", got)
	}
	again := load(t, paths, true)
	if again.Source != FromPicoLock || again.Imported || again.ComposerData == nil {
		t.Fatalf("after save: %+v", again)
	}
}

func TestSaveKeepsAnExistingSetting(t *testing.T) {
	paths := project(t)
	settings := []byte("workspace: [apps/*]\ncomposer-lock: false\n")
	writeFile(t, paths.PicoConfig, settings)
	loaded := load(t, paths, false)
	if err := Save(paths, &loaded.Lock, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(readFile(t, paths.PicoConfig), settings) {
		t.Fatal("Save rewrote pico.config.yaml")
	}
	saved, _ := ParsePicoLock(readFile(t, paths.PicoLock))
	if saved.ComposerLock != "" {
		t.Fatalf("composer-lock digest %q recorded with composer-lock off", saved.ComposerLock)
	}
	// The caller's lock is what Save wrote, so the install that fills in integrity next records none either.
	if err := SavePicoLock(paths, loaded.Lock, false); err != nil {
		t.Fatal(err)
	}
	if resaved, _ := ParsePicoLock(readFile(t, paths.PicoLock)); resaved.ComposerLock != "" {
		t.Fatalf("composer-lock digest %q recorded by the next SavePicoLock", resaved.ComposerLock)
	}
	// With composer-lock off, composer.lock is someone else's file and never overrides pico.lock.
	writeFile(t, paths.ComposerLock, bytes.Replace(readFile(t, paths.ComposerLock), []byte("shared/1.0.0.zip"), []byte("shared/1.0.1.zip"), 1))
	if again := load(t, paths, true); again.Source != FromPicoLock || again.ComposerData != nil {
		t.Fatalf("after composer.lock changed: %+v", again)
	}
}

func TestLoadReimportsAComposerLockChangedAfterPicoLock(t *testing.T) {
	paths := project(t)
	loaded := load(t, paths, false)
	for i := range loaded.Lock.Packages {
		loaded.Lock.Packages[i].Integrity = "sha256-" + loaded.Lock.Packages[i].Name
	}
	if err := Save(paths, &loaded.Lock, readFile(t, paths.ComposerLock)); err != nil {
		t.Fatal(err)
	}
	writeFile(t, paths.ComposerLock, bytes.Replace(readFile(t, paths.ComposerLock), []byte("shared/1.0.0.zip"), []byte("shared/1.0.1.zip"), 1))

	again := load(t, paths, false)
	if again.Source != FromComposerLock || !again.Imported {
		t.Fatalf("source %v imported %v", again.Source, again.Imported)
	}
	for _, p := range again.Lock.Packages {
		if (p.Integrity == "") != (p.Name == "vendor/shared") {
			t.Errorf("%s integrity %q", p.Name, p.Integrity)
		}
	}
	var frozen *FrozenError
	if _, err := Load(paths, true); !errors.As(err, &frozen) || !strings.Contains(err.Error(), "composer.lock") {
		t.Fatalf("frozen err = %v", err)
	}
}

func TestLoadKeepsPicoLockWhenComposerLockIsStale(t *testing.T) {
	paths := project(t)
	loaded := load(t, paths, false)
	if err := Save(paths, &loaded.Lock, readFile(t, paths.ComposerLock)); err != nil {
		t.Fatal(err)
	}
	// composer.json changed and Pico updated pico.lock only, as an update with composer.lock off would leave it.
	composerJSON := bytes.Replace(readFile(t, paths.Composer), []byte(`"require": {`), []byte(`"require": {"php": ">=8.1",`), 1)
	writeFile(t, paths.Composer, composerJSON)
	hash, err := ContentHash(composerJSON)
	if err != nil {
		t.Fatal(err)
	}
	pl := loaded.Lock
	pl.ContentHash = hash
	pl.ComposerLock = TextDigest([]byte("an older composer.lock"))
	writeFile(t, paths.PicoLock, pl.Encode())

	again := load(t, paths, true)
	if again.Source != FromPicoLock || again.ComposerData != nil || !again.ComposerLockStale {
		t.Fatalf("loaded %+v", again)
	}
}

func TestFrozenRejectsALockOutOfDateWithComposerJSON(t *testing.T) {
	paths := project(t)
	writeFile(t, paths.Composer, bytes.Replace(readFile(t, paths.Composer), []byte(`"require": {`), []byte(`"require": {"php": ">=8.1",`), 1))
	if loaded := load(t, paths, false); !loaded.Stale {
		t.Fatal("the lock was not reported stale")
	}
	var frozen *FrozenError
	if _, err := Load(paths, true); !errors.As(err, &frozen) {
		t.Fatalf("frozen err = %v", err)
	}
}

func TestLoadRejectsAnUnreadablePicoLock(t *testing.T) {
	for name, data := range map[string]string{
		"merge conflict": "<<<<<<< HEAD\n{\"format\": 1}\n=======\n",
		"unknown format": "{\"format\": 2, \"content-hash\": \"\", \"packages\": {}, \"packages-dev\": {}}\n",
	} {
		paths := project(t)
		writeFile(t, paths.PicoLock, []byte(data))
		if _, err := Load(paths, false); err == nil {
			t.Errorf("%s: no error", name)
		}
		if err := os.Remove(paths.ComposerLock); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(paths, false); err == nil {
			t.Errorf("%s without composer.lock: no error", name)
		}
	}
}

func TestLoadReportsAMissingComposerLockToRebuild(t *testing.T) {
	paths := project(t)
	loaded := load(t, paths, false)
	if err := Save(paths, &loaded.Lock, readFile(t, paths.ComposerLock)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(paths.ComposerLock); err != nil {
		t.Fatal(err)
	}
	if again := load(t, paths, false); again.Source != FromPicoLock || !again.ComposerLockMissing {
		t.Fatalf("loaded %+v", again)
	}
}

func TestSaveAddsTheSettingToAnExistingConfig(t *testing.T) {
	paths := project(t)
	writeFile(t, paths.PicoConfig, []byte("workspace: [apps/*]\n"))
	loaded := load(t, paths, false)
	if err := Save(paths, &loaded.Lock, readFile(t, paths.ComposerLock)); err != nil {
		t.Fatal(err)
	}
	if got := string(readFile(t, paths.PicoConfig)); got != "workspace: [apps/*]\ncomposer-lock: true\n" {
		t.Fatalf("pico.config.yaml = %q", got)
	}
}
