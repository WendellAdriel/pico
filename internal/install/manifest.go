package install

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/WendellAdriel/pico/internal/packages"
)

// Manifest returns a locked package's own composer.json before it is installed: from the store for a
// dist, fetched first when the store lacks it, from a path package's directory, or from git at the locked
// commit. It is nil when the package has none.
func (m *Manager) Manifest(pkg packages.Interface) ([]byte, error) {
	switch stringOf(pkg.Data().DistType) {
	case "path":
		url, err := distURL(pkg)
		if err != nil {
			return nil, err
		}
		return readOptional(filepath.Join(url, "composer.json"))
	case "":
		if stringOf(pkg.Data().SourceType) != "git" || m.Git == nil {
			return nil, fmt.Errorf("%s has no dist, and Pico cannot read a source-only package's composer.json without composer.lock yet", pkg.PrettyName())
		}
		path, _ := m.InstallPath(pkg)
		m.gitMu.Lock()
		defer m.gitMu.Unlock()
		return m.Git.FileAt(m.context(), sourceOf(pkg), "composer.json", path)
	}
	if m.Store == nil || m.Dists == nil {
		return nil, errors.New("dist installs are not configured")
	}
	entry, _, err := m.Dists.Fetch(m.context(), m.Store, distOf(pkg), m.integrityOf(pkg))
	if err != nil {
		return nil, err
	}
	data, err := m.Store.ReadFile(entry, "composer.json")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

func readOptional(path string) ([]byte, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- a path repository package from composer.json.
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}
