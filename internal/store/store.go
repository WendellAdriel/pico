package store

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
)

// FormatVersion names the store's directory. A layout change gets a new version, rebuilt from archives,
// and prune removes the old one.
const FormatVersion = "v1"

// Store is the shared content store (decision 0010). Content files live under files/ by SHA-256 and carry
// no mode; packages/ holds each package tree's index, keyed by its ID (Entry.ID); keys/ maps a package's
// download identity to the tree it produced. Everything is published by an atomic rename.
type Store struct {
	base string
	root string
	// shards records the files/ subdirectories this process saw exist, so storing a file needs no
	// directory check. Pico never removes them.
	shards [256]atomic.Bool
	// anonymousChecked and anonymousChmod record whether unnamed files came out 0644 without a chmod.
	anonymousChecked, anonymousChmod atomic.Bool
}

// DefaultDir is PICO_STORE_DIR, or the store directory in the OS's data directory.
func DefaultDir(getenv func(string) (string, bool)) (string, error) {
	if dir, ok := getenv("PICO_STORE_DIR"); ok && dir != "" {
		return dir, nil
	}
	data, err := DataDir(getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(data, "pico", "store"), nil
}

// DataDir is the folder Pico keeps its data under: XDG_DATA_HOME or ~/.local/share on Linux, and
// ~/Library/Application Support on macOS.
func DataDir(getenv func(string) (string, bool)) (string, error) {
	switch runtime.GOOS {
	case "darwin":
		home, err := homeDir(getenv)
		return filepath.Join(home, "Library", "Application Support"), err
	}
	if dir, ok := getenv("XDG_DATA_HOME"); ok && filepath.IsAbs(dir) {
		return dir, nil
	}
	home, err := homeDir(getenv)
	return filepath.Join(home, ".local", "share"), err
}

func homeDir(getenv func(string) (string, bool)) (string, error) {
	if home, ok := getenv("HOME"); ok && home != "" {
		return home, nil
	}
	return "", errors.New("HOME is not set, so Pico cannot place its store; set PICO_STORE_DIR")
}

// Open returns the store under base, creating its directories.
func Open(base string) (*Store, error) {
	s := &Store{base: base, root: filepath.Join(base, FormatVersion)}
	for _, dir := range []string{"files", "packages", "keys", "leases", "locks", "tmp"} {
		if err := os.MkdirAll(filepath.Join(s.root, dir), 0o755); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// OpenExisting returns the store under base without creating anything, for commands that only read it.
// A store that does not exist yet reads as empty.
func OpenExisting(base string) *Store {
	return &Store{base: base, root: filepath.Join(base, FormatVersion)}
}

// Root is the directory of the current format version.
func (s *Store) Root() string { return s.root }

// TempDir creates a private directory on the store's filesystem, so its files can be renamed into the
// store. Import removes it; prune removes ones a crashed process left.
func (s *Store) TempDir() (string, error) {
	return os.MkdirTemp(filepath.Join(s.root, "tmp"), "stage-")
}

// ensureShard creates the files/ subdirectory of sum unless this process already saw it.
func (s *Store) ensureShard(sum string) error {
	hi, lo := lowerHexDigit(sum[0]), lowerHexDigit(sum[1])
	if hi < 0 || lo < 0 {
		return os.MkdirAll(filepath.Dir(s.filePath(sum)), 0o755)
	}
	n := hi<<4 | lo
	if s.shards[n].Load() {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.filePath(sum)), 0o755); err != nil {
		return err
	}
	s.shards[n].Store(true)
	return nil
}

// lowerHexDigit is the value of a lowercase hex digit, or -1.
func lowerHexDigit(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	}
	return -1
}

func (s *Store) filePath(sum string) string {
	return filepath.Join(s.root, "files", sum[:2], sum[2:])
}

func (s *Store) packagePath(id string) (string, error) {
	integrity, modes, hasModes := strings.Cut(id, ".")
	digest, err := digestHex(integrity)
	if err != nil {
		return "", err
	}
	name := digest[2:]
	if hasModes {
		if !validModes(modes) {
			return "", fmt.Errorf("%q is not a package index ID", id)
		}
		name += "." + modes
	}
	return filepath.Join(s.root, "packages", digest[:2], name+".json"), nil
}

// validModes accepts the "x" and 16 hex digits Entry.ID appends for executable files.
func validModes(modes string) bool {
	digits, ok := strings.CutPrefix(modes, "x")
	if !ok || len(digits) != 16 {
		return false
	}
	_, err := hex.DecodeString(digits)
	return err == nil
}

func hashName(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// digestHex turns "sha256-<base64>" into the hex digest the store names files by.
func digestHex(integrity string) (string, error) {
	encoded, ok := strings.CutPrefix(integrity, "sha256-")
	if !ok {
		return "", fmt.Errorf("%q is not a sha256 integrity value", integrity)
	}
	digest, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(digest) != sha256.Size {
		return "", fmt.Errorf("%q is not a sha256 integrity value", integrity)
	}
	return hex.EncodeToString(digest), nil
}

// publishJSON writes value to path through a temporary file and a rename, so readers never see a
// partial document.
func (s *Store) publishJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return s.publishBytes(path, data)
}

// publishBytes writes data to path by rename. It does not sync: after a crash the file can be empty or cut
// short, and readRecord reads such a file as missing, so the package is fetched again.
func (s *Store) publishBytes(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	temp, err := s.tempFile()
	if err != nil {
		return err
	}
	_, writeErr := temp.Write(data)
	closeErr := temp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = os.Remove(temp.Name())
		return err
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		_ = os.Remove(temp.Name())
		return err
	}
	return nil
}

func (s *Store) tempFile() (*os.File, error) {
	return os.CreateTemp(filepath.Join(s.root, "tmp"), "file-")
}

func readJSON(path string, value any) (bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(data, value); err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	return true, nil
}

// readRecord is readJSON for package indexes and key records, where a file that is not valid JSON was
// left by a crash and reads as missing.
func readRecord(path string, value any) (bool, error) {
	ok, err := readJSON(path, value)
	if _, damaged := errors.AsType[*json.SyntaxError](err); damaged {
		return false, nil
	}
	return ok, err
}
