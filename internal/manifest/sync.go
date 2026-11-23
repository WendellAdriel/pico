package manifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Files are a project's manifests. YAML is empty when composer.json is the manifest.
type Files struct {
	YAML, JSON string
}

// Resolve picks the manifest (decision 3): COMPOSER naming a .yaml or .yml file selects that YAML manifest
// and the .json beside it, any other COMPOSER value is a composer.json, and without COMPOSER pico.yaml is
// the manifest when it exists.
func Resolve(composer string, exists func(string) bool) Files {
	if composer != "" {
		for _, ext := range []string{".yaml", ".yml"} {
			if base, ok := strings.CutSuffix(composer, ext); ok {
				return Files{YAML: composer, JSON: base + ".json"}
			}
		}
		return Files{JSON: composer}
	}
	if exists(FileName) {
		return Files{YAML: FileName, JSON: "./composer.json"}
	}
	return Files{JSON: "./composer.json"}
}

// HandEditError stops a command when composer.json is not the file Pico generated from pico.yaml.
type HandEditError struct{ Files Files }

func (e *HandEditError) Error() string {
	json, yaml := filepath.Base(e.Files.JSON), filepath.Base(e.Files.YAML)
	return json + " was edited by hand. Pico generates it from " + yaml + ": move the change into " + yaml + ", or run pico init --force to convert " + json + " again."
}

func (e *HandEditError) Card() ui.Card {
	json, yaml := ui.Escape(filepath.Base(e.Files.JSON)), ui.Escape(filepath.Base(e.Files.YAML))
	return ui.Card{
		Tone:  ui.ToneError,
		Title: json + " was edited by hand",
		Body:  []string{"Pico generates " + json + " from " + yaml + ", and the two no longer match. Nothing was changed."},
		Try:   []string{"Move the change into " + yaml, "pico init --force, to convert " + json + " into " + yaml + " again"},
	}
}

// Sync writes composer.json from pico.yaml when it is missing or is a file Pico generated earlier, and
// returns a HandEditError otherwise. storeDir holds the local record of the last generated file; the
// committed record is pico.lock's composer-json digest. Without either, committed reports whether git
// holds composer.json unchanged, as on a fresh clone of a project that commits no pico.lock.
func Sync(files Files, picoLock, storeDir string, committed func(path string) bool) error {
	yaml, err := os.ReadFile(files.YAML) // #nosec G304 -- the project's manifest.
	if err != nil {
		return err
	}
	generated, err := ToJSON(yaml)
	if err != nil {
		return err
	}
	current, err := os.ReadFile(files.JSON) // #nosec G304 -- the project's generated manifest.
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	case bytes.Equal(bytes.ReplaceAll(current, []byte("\r\n"), []byte("\n")), generated):
		// A CRLF checkout is left alone. Recorded even when unchanged, so a project without pico.lock, such
		// as a library, can edit pico.yaml.
		record(storeDir, files.JSON, generated)
		return nil
	case !generatedEarlier(lock.TextDigest(current), picoLock, recordPath(storeDir, files.JSON)) && (committed == nil || !committed(files.JSON)):
		return &HandEditError{Files: files}
	}
	return Write(files.JSON, generated, picoLock, storeDir)
}

// Tracked is a pico.yaml project after Sync. The command that runs next may change composer.json, as
// require does, and Finish carries the change into pico.yaml.
type Tracked struct {
	files              Files
	generated          []byte
	picoLock, storeDir string
}

// Track syncs composer.json from pico.yaml and returns the project to finish after the command.
func Track(files Files, picoLock, storeDir string, committed func(path string) bool) (*Tracked, error) {
	if err := Sync(files, picoLock, storeDir, committed); err != nil {
		return nil, err
	}
	generated, err := os.ReadFile(files.JSON) // #nosec G304 -- the project's generated manifest.
	if err != nil {
		return nil, err
	}
	t := &Tracked{files: files, generated: generated, picoLock: picoLock, storeDir: storeDir}
	for _, path := range []*string{&t.files.YAML, &t.files.JSON, &t.picoLock} {
		if abs, err := filepath.Abs(*path); err == nil {
			*path = abs
		}
	}
	return t, nil
}

// Files returns the project's manifests, with absolute paths.
func (t *Tracked) Files() Files { return t.files }

// Finish writes pico.yaml from composer.json when the command changed composer.json, then writes
// composer.json in the form Pico generates, with the same data and content hash.
func (t *Tracked) Finish() error {
	current, err := os.ReadFile(t.files.JSON) // #nosec G304 -- the project's generated manifest.
	if errors.Is(err, fs.ErrNotExist) || err == nil && bytes.Equal(current, t.generated) {
		return nil
	}
	if err != nil {
		return err
	}
	yaml, err := os.ReadFile(t.files.YAML) // #nosec G304 -- the project's manifest.
	if err != nil {
		return err
	}
	updated, err := Update(yaml, current)
	if err != nil {
		return fmt.Errorf("%s changed, and Pico could not write the change into %s: %w", filepath.Base(t.files.JSON), filepath.Base(t.files.YAML), err)
	}
	generated, err := ToJSON(updated)
	if err != nil {
		return err
	}
	if !bytes.Equal(updated, yaml) {
		if err := fsutil.SafeFilePutContents(t.files.YAML, updated, 0o666); err != nil {
			return err
		}
	}
	return Write(t.files.JSON, generated, t.picoLock, t.storeDir)
}

// Write publishes a generated composer.json and records its digest in pico.lock, when the project has
// one, and locally. Keeping pico.lock's record current lets a teammate who pulls both files edit pico.yaml.
func Write(path string, generated []byte, picoLock, storeDir string) error {
	if err := fsutil.SafeFilePutContents(path, generated, 0o666); err != nil {
		return err
	}
	if data, err := os.ReadFile(picoLock); err == nil { // #nosec G304 -- the project's lock.
		if updated := lock.SetComposerJSONDigest(data, lock.TextDigest(generated)); !bytes.Equal(updated, data) {
			if err := fsutil.SafeFilePutContents(picoLock, updated, 0o666); err != nil {
				return err
			}
		}
	}
	record(storeDir, path, generated)
	return nil
}

// record keeps the digest of a generated composer.json in the store. It is best effort: without it, a
// pico.yaml edit in a project without pico.lock counts as a hand edit.
func record(storeDir, composerJSON string, generated []byte) {
	path := recordPath(storeDir, composerJSON)
	if path == "" {
		return
	}
	digest := []byte(lock.TextDigest(generated))
	if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, digest) { // #nosec G304 -- a path under Pico's store.
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o777)
	_ = os.WriteFile(path, digest, 0o600) // #nosec G703 -- a path under Pico's store.
}

func generatedEarlier(digest, picoLock, record string) bool {
	if data, err := os.ReadFile(picoLock); err == nil && lock.ComposerJSONDigest(data) == digest { // #nosec G304 -- the project's lock.
		return true
	}
	data, err := os.ReadFile(record) // #nosec G304 -- a path under Pico's store.
	return err == nil && string(data) == digest
}

// recordPath is the local record for one composer.json, keyed by its absolute path, or "" without a store.
func recordPath(storeDir, composerJSON string) string {
	if storeDir == "" {
		return ""
	}
	abs, err := filepath.Abs(composerJSON)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256([]byte(abs))
	return filepath.Join(storeDir, "manifests", hex.EncodeToString(sum[:16]))
}
