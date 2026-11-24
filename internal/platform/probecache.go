package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/filesig"
	"github.com/WendellAdriel/pico/internal/fsutil"
)

// probeEnv are the variables that change what PHP loads at startup, besides the PHP binary itself.
var probeEnv = []string{"PHPRC", "PHP_INI_SCAN_DIR", "LD_LIBRARY_PATH", "LD_PRELOAD", "ICU_DATA", "OPENSSL_CONF", "MAGICK_HOME"}

// cachedProbe is a probe's output with the state of every file it listed.
type cachedProbe struct {
	Files  map[string]string `json:"files"`
	Output json.RawMessage   `json:"output"`
}

// CachedProbe is Probe with its output kept in dir, one file per PHP binary and startup environment. A
// cached output is used while every file the probe listed is unchanged. Only a probe that could list
// every file PHP mapped, which means Linux, is cached, because elsewhere a library update would go unseen.
func CachedProbe(ctx context.Context, php, dir string, environ []string) (*Facts, error) {
	path := filepath.Join(dir, probeKey(php, environ)+".json")
	if output, ok := readCachedProbe(path); ok {
		return readProbe(ctx, output, environ)
	}
	start := time.Now()
	output, err := runProbe(ctx, php, environ)
	if err != nil {
		return nil, err
	}
	saveProbe(path, output, start)
	return readProbe(ctx, output, environ)
}

func probeKey(php string, environ []string) string {
	h := sha256.New()
	// The version changes when the probe reads more facts.
	h.Write([]byte("2\x00" + php + "\x00"))
	for _, name := range probeEnv {
		value, ok := lookup(environ, name)
		if ok {
			h.Write([]byte(name + "=" + value))
		}
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

func lookup(environ []string, name string) (string, bool) {
	if environ == nil {
		return os.LookupEnv(name)
	}
	for i := len(environ) - 1; i >= 0; i-- {
		if value, ok := strings.CutPrefix(environ[i], name+"="); ok {
			return value, true
		}
	}
	return "", false
}

func readCachedProbe(path string) ([]byte, bool) {
	data, err := os.ReadFile(path) // #nosec G304 -- Pico's own cache file.
	if err != nil {
		return nil, false
	}
	var cached cachedProbe
	if json.Unmarshal(data, &cached) != nil || len(cached.Files) == 0 {
		return nil, false
	}
	for file, want := range cached.Files {
		sig := filesig.Missing
		if info, err := os.Stat(file); err == nil {
			sig = filesig.Of(info)
		}
		if sig.String() != want {
			return nil, false
		}
	}
	return cached.Output, true
}

// saveProbe caches output unless a file it depends on changed too recently for its timestamp to show
// another change, or the probe could not list them all. A failed write only costs the next run a probe.
func saveProbe(path string, output []byte, start time.Time) {
	var listed struct {
		Files    []string `json:"files"`
		Complete bool     `json:"filesComplete"`
	}
	if json.Unmarshal(output, &listed) != nil || !listed.Complete {
		return
	}
	cached := cachedProbe{Files: map[string]string{}, Output: output}
	for _, file := range listed.Files {
		sig := filesig.Missing
		if info, err := os.Stat(file); err == nil {
			sig = filesig.Of(info)
			if recent := start.Add(-2 * time.Second).UnixNano(); sig.Mtime > recent || sig.Ctime > recent {
				return
			}
		}
		cached.Files[file] = sig.String()
	}
	data, err := json.Marshal(cached)
	if err != nil || os.MkdirAll(filepath.Dir(path), 0o755) != nil {
		return
	}
	_ = fsutil.SafeFilePutContents(path, data, 0o644)
}
