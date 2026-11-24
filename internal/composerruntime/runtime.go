// Package composerruntime unpacks the PHP side of the bridge: the trimmed Composer classes that scripts and
// plugins run on (decision 0004) and the bridge host. Rebuild the runtime with go run ./tools/runtime.
package composerruntime

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/bridge"
)

var (
	//go:embed composer.tar.gz
	runtimeArchive []byte
	//go:embed VERSION
	version string
)

// Paths are the unpacked runtime's Composer folder and the bridge host script.
type Paths struct {
	Composer string
	Host     string
}

// ComposerVersion is the Composer release the runtime's classes come from.
func ComposerVersion() string {
	return strings.Fields(version)[0]
}

// Install unpacks the runtime under dir, a folder of the store, unless an earlier run did. Each runtime and
// host combination gets its own folder, which is complete once it exists.
func Install(dir string) (Paths, error) {
	key, err := installKey()
	if err != nil {
		return Paths{}, err
	}
	target := filepath.Join(dir, key)
	paths := Paths{Composer: filepath.Join(target, "composer"), Host: filepath.Join(target, "bridge", "host.php")}
	if _, err := os.Stat(target); err == nil {
		return paths, nil
	}
	if err := os.MkdirAll(dir, 0o777); err != nil { // #nosec G301 -- a store folder; the umask applies.
		return Paths{}, err
	}
	staging, err := os.MkdirTemp(dir, ".unpack-")
	if err != nil {
		return Paths{}, err
	}
	defer func() { _ = os.RemoveAll(staging) }()
	if err := unpackRuntime(filepath.Join(staging, "composer")); err != nil {
		return Paths{}, err
	}
	if err := copyHost(filepath.Join(staging, "bridge")); err != nil {
		return Paths{}, err
	}
	if err := os.Rename(staging, target); err != nil {
		// Another Pico unpacked the same runtime meanwhile.
		if _, statErr := os.Stat(target); statErr == nil {
			return paths, nil
		}
		return Paths{}, err
	}
	return paths, nil
}

// installKey names the folder after the runtime and the host files, so a new build never reuses old files.
func installKey() (string, error) {
	h := sha256.New()
	h.Write([]byte(version))
	err := fs.WalkDir(bridge.Files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := bridge.Files.ReadFile(name)
		h.Write([]byte(name + "\x00"))
		h.Write(data)
		return err
	})
	return hex.EncodeToString(h.Sum(nil)[:12]), err
}

func unpackRuntime(dir string) error {
	zipped, err := gzip.NewReader(bytes.NewReader(runtimeArchive))
	if err != nil {
		return err
	}
	tr := tar.NewReader(zipped)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := path.Clean(header.Name)
		if header.Typeflag != tar.TypeReg || !fs.ValidPath(name) {
			return errors.New("unexpected entry in the PHP runtime: " + header.Name)
		}
		if err := writeFile(filepath.Join(dir, filepath.FromSlash(name)), tr, runtimeMode(header.Mode)); err != nil {
			return err
		}
	}
}

func copyHost(dir string) error {
	return fs.WalkDir(bridge.Files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		f, err := bridge.Files.Open(name)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		return writeFile(filepath.Join(dir, filepath.FromSlash(name)), f, 0o644)
	})
}

func writeFile(file string, r io.Reader, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o777); err != nil { // #nosec G301 -- a store folder; the umask applies.
		return err
	}
	out, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode) // #nosec G304 -- inside the staging folder.
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, r); err != nil { // #nosec G110 -- the archive is embedded in Pico.
		_ = out.Close()
		return err
	}
	return out.Close()
}

// runtimeMode keeps only whether a runtime file is executable.
func runtimeMode(mode int64) os.FileMode {
	if mode&0o111 != 0 {
		return 0o755
	}
	return 0o644
}
