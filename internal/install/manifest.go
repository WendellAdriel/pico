package install

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/WendellAdriel/pico/internal/download"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/vcs"
)

// Manifest returns a locked package's own composer.json before it is installed: from the store for a
// dist, fetched first when the store lacks it, from a path package's directory, or from git at the locked
// commit. It is nil when the package has none.
func (m *Manager) Manifest(pkg packages.Interface) ([]byte, error) {
	switch phpjson.Deref(pkg.Data().DistType) {
	case "path":
		url, err := distURL(pkg)
		if err != nil {
			return nil, err
		}
		return readOptional(filepath.Join(url, "composer.json"))
	case "":
		if m.Offline && (m.Git == nil || !m.Git.HasReference(m.context(), sourceOf(pkg))) {
			// Reading it would sync the mirror; the offline check lists it with every other missing input.
			return nil, download.ErrNotStored
		}
		reader, ok := m.source(phpjson.Deref(pkg.Data().SourceType)).(sourceFileReader)
		if !ok {
			return nil, fmt.Errorf("%s has no dist, and Pico cannot read a source-only package's composer.json without composer.lock yet", pkg.PrettyName())
		}
		path, _ := m.InstallPath(pkg)
		m.sourceMu.Lock()
		defer m.sourceMu.Unlock()
		return reader.FileAt(m.context(), sourceOf(pkg), "composer.json", path)
	}
	if m.Store == nil || m.Dists == nil {
		return nil, errors.New("dist installs are not configured")
	}
	ctx := m.context()
	if m.Offline {
		ctx = download.StoreOnly(ctx)
	}
	entry, fetched, err := m.Dists.Fetch(ctx, m.Store, distOf(pkg), m.integrityOf(pkg))
	if err != nil {
		return nil, err
	}
	if !fetched.FromStore {
		m.entriesMu.Lock()
		if m.downloadedEarly == nil {
			m.downloadedEarly = map[string]bool{}
		}
		m.downloadedEarly[pkg.Name()] = true
		m.entriesMu.Unlock()
	}
	data, err := m.Store.ReadFile(entry, "composer.json")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// sourceFileReader reads a file at a source package's reference without installing it.
type sourceFileReader interface {
	FileAt(ctx context.Context, pkg vcs.SourcePackage, file, path string) ([]byte, error)
}

func readOptional(path string) ([]byte, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- a path repository package from composer.json.
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}
