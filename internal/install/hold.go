package install

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/ui"
)

// heldPackage is a package an uninstall removed while Hold was set.
type heldPackage struct {
	pkg  packages.Interface
	path string
	// digest is the patches its files carried.
	digest string
	// files is where its files wait, "" until installed.json records the uninstall.
	files string
}

func (m *Manager) heldDir() string { return filepath.Join(m.VendorDir, "composer", ".pico-held") }

// hold notes pkg before an uninstall removes it, when Hold is set.
func (m *Manager) hold(pkg packages.Interface) {
	if !m.Hold {
		return
	}
	m.held = append(m.held, heldPackage{pkg: pkg, path: m.basePath(pkg), digest: m.patches.digests[pkg.Name()]})
}

// keepHeld moves the files of held packages out of the transaction area before it deletes them.
func (m *Manager) keepHeld() error {
	for i := range m.held {
		h := &m.held[i]
		if h.files != "" {
			continue
		}
		files := filepath.Join(m.heldDir(), strconv.Itoa(i))
		kept, err := m.tx.keep(h.path, files)
		if err != nil {
			return err
		}
		if kept {
			h.files = files
		}
	}
	return nil
}

// Restore puts back, as they were, the held packages that are not installed again, and records them in
// installed.json. Then it releases the rest.
func (m *Manager) Restore(local resolve.LocalRepository, devMode bool) (err error) {
	defer func() { err = errors.Join(err, m.Release()) }()
	if len(m.held) == 0 {
		return nil
	}
	if m.tx == nil {
		// The failed operation could not open the transaction area, so nothing waits in it.
		m.tx = &transaction{dir: filepath.Join(m.VendorDir, "composer", ".pico-tx")}
	}
	if m.patches, err = loadPatchState(m.VendorDir); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, m.patches.save()) }()
	var restored []string
	for _, h := range m.held {
		if has, _ := local.HasPackage(h.pkg); has {
			continue
		}
		if err := m.restore(h); err != nil {
			return err
		}
		if err := addIfMissing(local, h.pkg); err != nil {
			return err
		}
		m.patches.set(h.pkg.Name(), h.digest)
		restored = append(restored, h.pkg.PrettyName())
	}
	if err := m.write(local, devMode); err != nil {
		return err
	}
	// Composer has no such line, so only a drawn command says what it put back.
	if len(restored) > 0 && m.IO.DrawsCards() {
		m.IO.Notify(ui.Normal, ui.Note("", "Kept the installed packages",
			ui.Escape("The reinstall stopped, so Pico put back what it had removed: "+strings.Join(restored, ", ")+".")))
	}
	return nil
}

// restore puts a held package's files back: the ones kept aside, or a new link for a linked path package.
// A metapackage has no files.
func (m *Manager) restore(h heldPackage) error {
	switch {
	case h.files != "":
		if err := removePath(h.path); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(h.path), 0o777); err != nil {
			return err
		}
		if err := os.Rename(h.files, h.path); err != nil {
			return err
		}
	case kindOf(h.pkg) == "path":
		if err := m.installCode(h.pkg, h.path, false); err != nil {
			return err
		}
	default:
		return nil
	}
	return m.Binaries.Install(h.pkg, h.path, false)
}

// Release deletes the files of held packages and stops holding.
func (m *Manager) Release() error {
	m.held, m.Hold = nil, false
	return os.RemoveAll(m.heldDir())
}
