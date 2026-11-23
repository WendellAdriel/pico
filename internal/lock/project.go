package lock

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/config"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Paths are a project's manifest, its two lock files and pico.config.yaml. YAML is the pico.yaml that
// composer.json is generated from, empty when composer.json is the manifest.
type Paths struct {
	Composer, ComposerLock, PicoLock, PicoConfig, YAML string
}

// ProjectPaths names composer.lock as Composer's Factory::getLockFile does: the manifest's name with .json
// replaced by .lock, or .lock appended. pico.lock and pico.config.yaml sit next to the manifest.
func ProjectPaths(composerFile string) Paths {
	dir := filepath.Dir(composerFile)
	composerLock := composerFile + ".lock"
	if strings.HasSuffix(composerFile, ".json") {
		composerLock = strings.TrimSuffix(composerFile, "json") + "lock"
	}
	paths := Paths{Composer: composerFile, ComposerLock: composerLock, PicoLock: filepath.Join(dir, "pico.lock"), PicoConfig: filepath.Join(dir, config.FileName)}
	for _, yaml := range yamlManifests(composerFile) {
		if _, err := os.Stat(yaml); err == nil {
			paths.YAML = yaml
			break
		}
	}
	return paths
}

// yamlManifests are the YAML files composerFile may be generated from: pico.yaml for composer.json, and
// x.yaml or x.yml for any other x.json.
func yamlManifests(composerFile string) []string {
	if filepath.Base(composerFile) == "composer.json" {
		return []string{filepath.Join(filepath.Dir(composerFile), "pico.yaml")}
	}
	base, ok := strings.CutSuffix(composerFile, ".json")
	if !ok {
		return nil
	}
	return []string{base + ".yaml", base + ".yml"}
}

// composerJSONDigest is the digest pico.lock records for a composer.json generated from pico.yaml.
func composerJSONDigest(paths Paths) (string, error) {
	if paths.YAML == "" {
		return "", nil
	}
	data, err := os.ReadFile(paths.Composer) // #nosec G304 -- the project's generated manifest.
	if err != nil {
		return "", err
	}
	return TextDigest(data), nil
}

// Loaded is what an install reads from a project's lock files (decision 0002).
type Loaded struct {
	Source LockSource
	Lock   PicoLock
	// Imported means Lock came from composer.lock and pico.lock must be written with it.
	Imported bool
	// ComposerData is composer.lock decoded with arrays for objects, when it matches Lock. installed.json is
	// built from it, because only composer.lock has the registry metadata Composer writes there.
	ComposerData *phpjson.Array
	// Stale means the lock was resolved for another composer.json.
	Stale bool
	// ComposerLockStale means pico.lock is newer than composer.lock, which the next write replaces.
	ComposerLockStale bool
	// ComposerLockMissing means composer-lock is on but composer.lock is gone, so it must be rebuilt.
	ComposerLockMissing bool
	// WritesComposerLock is the composer-lock setting, or its default when pico.config.yaml has none.
	WritesComposerLock bool
}

// FrozenError is a lock that a frozen install cannot use as it is.
type FrozenError struct{ Reason string }

func (e *FrozenError) Error() string {
	return "The lock files cannot be used for a frozen install: " + e.Reason
}

func (e *FrozenError) Card() ui.Card {
	reason := e.Reason
	if reason != "" {
		reason = strings.ToUpper(reason[:1]) + reason[1:] + "."
	}
	return ui.Card{Tone: ui.ToneError, Title: "The lock files are out of date",
		Body: []string{ui.Escape(reason), "A frozen install only uses lock files that match."},
		Try:  []string{"<pico-name>pico install</pico-name> <pico-muted>without --frozen writes them</pico-muted>"}}
}

// Load reads the lock files without writing anything and decides which one is current. With composer-lock
// off, composer.lock belongs to someone else and only matters while there is no pico.lock. A frozen load
// fails rather than import a newer composer.lock or use a lock resolved for another composer.json.
func Load(paths Paths, frozen bool) (*Loaded, error) {
	composerJSON, err := os.ReadFile(paths.Composer)
	if err != nil {
		return nil, err
	}
	contentHash, err := ContentHash(composerJSON)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", paths.Composer, err)
	}
	picoData, err := readOptional(paths.PicoLock)
	if err != nil {
		return nil, err
	}
	composerData, err := readOptional(paths.ComposerLock)
	if err != nil {
		return nil, err
	}
	settings, err := config.Load(filepath.Dir(paths.PicoConfig))
	if err != nil {
		return nil, err
	}
	writesComposerLock := composerData != nil
	if settings.ComposerLock != nil {
		writesComposerLock = *settings.ComposerLock
	}
	compared := composerData
	if picoData != nil && !writesComposerLock {
		compared = nil
	}
	source, err := Choose(picoData, compared, contentHash)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", paths.PicoLock, err)
	}

	loaded := &Loaded{Source: source, WritesComposerLock: writesComposerLock}
	switch source {
	case NeedsUpdate:
		if frozen {
			return nil, &FrozenError{Reason: "there is no lock file"}
		}
		return loaded, nil
	case FromComposerLock:
		if frozen && picoData != nil {
			return nil, &FrozenError{Reason: filepath.Base(paths.ComposerLock) + " changed after pico.lock was written"}
		}
		if frozen {
			return nil, &FrozenError{Reason: "there is no " + filepath.Base(paths.PicoLock) + " yet"}
		}
		if err := loaded.importComposerLock(composerData, picoData); err != nil {
			return nil, fmt.Errorf("%s: %w", paths.ComposerLock, err)
		}
	case FromPicoLock:
		if loaded.Lock, err = ParsePicoLock(picoData); err != nil {
			return nil, fmt.Errorf("%s: %w", paths.PicoLock, err)
		}
		if writesComposerLock {
			if err := loaded.matchComposerLock(composerData); err != nil {
				return nil, fmt.Errorf("%s: %w", paths.ComposerLock, err)
			}
		}
	}
	loaded.Stale = loaded.Lock.ContentHash != contentHash
	if frozen && loaded.Stale {
		return nil, &FrozenError{Reason: "the lock file is not up to date with " + filepath.Base(paths.Composer)}
	}
	return loaded, nil
}

// importComposerLock converts composer.lock, keeping the integrity values of an earlier pico.lock.
func (l *Loaded) importComposerLock(composerData, picoData []byte) error {
	lock, err := Import(composerData)
	if err != nil {
		return err
	}
	if picoData != nil {
		previous, err := ParsePicoLock(picoData)
		if err != nil {
			return err
		}
		lock.KeepIntegrity(previous)
	}
	l.Lock, l.Imported = lock, true
	l.ComposerData, err = decodeLock(composerData)
	return err
}

func (l *Loaded) matchComposerLock(composerData []byte) error {
	switch {
	case composerData == nil:
		l.ComposerLockMissing = true
	case TextDigest(composerData) == l.Lock.ComposerLock:
		var err error
		l.ComposerData, err = decodeLock(composerData)
		return err
	default:
		l.ComposerLockStale = true
	}
	return nil
}

func decodeLock(data []byte) (*phpjson.Array, error) {
	decoded, err := phpjson.DecodeString(string(data), true)
	if err != nil {
		return nil, err
	}
	lock, ok := decoded.(*phpjson.Array)
	if !ok {
		return nil, errors.New("the lock file is not a JSON object")
	}
	return lock, nil
}

// Save publishes a lock. composer.lock is written first and pico.lock last, recording composer.lock's
// digest, so a crash between them leaves a composer.lock that Load sees as newer and imports again. A nil
// composerLock means composer-lock is off. The first save records the setting in pico.config.yaml.
func Save(paths Paths, lock PicoLock, composerLock []byte) error {
	_, err := os.Stat(paths.PicoLock)
	first := errors.Is(err, fs.ErrNotExist)
	if lock.ComposerJSON, err = composerJSONDigest(paths); err != nil {
		return err
	}
	lock.ComposerLock = ""
	if composerLock != nil {
		if err := fsutil.SafeFilePutContents(paths.ComposerLock, composerLock, 0o666); err != nil {
			return err
		}
		lock.ComposerLock = TextDigest(composerLock)
	}
	if first {
		if err := config.RecordComposerLock(filepath.Dir(paths.PicoConfig), composerLock != nil); err != nil {
			return err
		}
	}
	return fsutil.SafeFilePutContents(paths.PicoLock, lock.Encode(), 0o666)
}

// SavePicoLock writes pico.lock alone, keeping the composer.lock digest it already records, as an install
// does after it imports a lock or fills in integrity values.
func SavePicoLock(paths Paths, lock PicoLock, writesComposerLock bool) error {
	if err := config.RecordComposerLock(filepath.Dir(paths.PicoConfig), writesComposerLock); err != nil {
		return err
	}
	digest, err := composerJSONDigest(paths)
	if err != nil {
		return err
	}
	lock.ComposerJSON = digest
	return fsutil.SafeFilePutContents(paths.PicoLock, lock.Encode(), 0o666)
}

// readOptional returns nil for a missing file.
func readOptional(path string) ([]byte, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- the project's own files.
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}
