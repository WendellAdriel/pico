package install

import (
	"fmt"
	"os"
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/store"
	"github.com/WendellAdriel/pico/internal/ui"
)

// installCode places a package. Git clones and store copies land in the staging area first, and path
// packages are linked or mirrored there, so the package appears all at once.
func (m *Manager) installCode(pkg packages.Interface, path string, output bool) error {
	if isSource(pkg) {
		return m.staged(path, func(stage string) error {
			source := sourceOf(pkg)
			source.Path = path
			if err := m.source(kindOf(pkg)).Install(m.context(), source, stage); err != nil {
				return err
			}
			return m.patch(pkg, stage)
		})
	}
	if kindOf(pkg) == "path" {
		if m.path.present(pkg, path) {
			return m.path.install(pkg, path, "", output)
		}
		return m.staged(path, func(stage string) error { return m.path.install(pkg, path, stage, output) })
	}
	if output {
		m.showOperation(resolve.InstallOperation{Package: pkg}, archiveAppendix(pkg))
	}
	if err := m.staged(path, func(stage string) error {
		if err := m.materialize(pkg, stage); err != nil {
			return err
		}
		return m.patch(pkg, stage)
	}); err != nil {
		return err
	}
	// Patched files differ from the store's, so the autoload dump must not reuse what it knows of them.
	if m.patchDigest(pkg) != "" {
		return nil
	}
	if m.Written == nil {
		m.Written = map[string]*store.Entry{}
	}
	m.Written[path] = m.Entries[pkg.Name()]
	return nil
}

// prestage materializes a fetched package into a staging directory while other downloads still run, so
// its operation only moves the directory into place. vendor/ stays untouched until every download is done,
// and the transaction removes unused staging directories.
func (m *Manager) prestage(pkg packages.Interface, entry *store.Entry) error {
	if m.DownloadOnly || m.tx == nil {
		return nil
	}
	dir, err := m.tx.stage()
	if err != nil {
		return err
	}
	if _, err := m.Store.Materialize(entry, dir, m.modeFor(pkg), min(m.Workers, max(2, m.Workers/4, len(entry.Files)/64))); err != nil {
		_ = removePath(dir)
		return err
	}
	m.preparedMu.Lock()
	defer m.preparedMu.Unlock()
	m.prepared[pkg.Name()] = dir
	return nil
}

func (m *Manager) materialize(pkg packages.Interface, stage string) error {
	m.preparedMu.Lock()
	dir, ok := m.prepared[pkg.Name()]
	delete(m.prepared, pkg.Name())
	m.preparedMu.Unlock()
	if ok {
		return os.Rename(dir, stage)
	}
	entry := m.Entries[pkg.Name()]
	if entry == nil {
		return fmt.Errorf("%s was not downloaded", pkg.PrettyName())
	}
	_, err := m.Store.Materialize(entry, stage, m.modeFor(pkg), m.Workers)
	return err
}

// StoredIDs returns the store index IDs of the installed packages that came from the store: the entry
// this run fetched, or for a package it left alone, the entry the store recorded for its download.
func (m *Manager) StoredIDs(installed []packages.Interface) ([]string, error) {
	var ids []string
	for _, pkg := range installed {
		entry, err := m.StoredEntry(pkg)
		if err != nil {
			return nil, err
		}
		if entry != nil {
			ids = append(ids, entry.ID())
		}
	}
	return ids, nil
}

// StoredEntry is the store entry of an installed package: the one this run fetched, or else the one the
// store recorded for its download. It is nil for a package the store does not hold.
func (m *Manager) StoredEntry(pkg packages.Interface) (*store.Entry, error) {
	if entry := m.Entries[pkg.Name()]; entry != nil {
		return entry, nil
	}
	if m.Store == nil || m.Dists == nil || isSource(pkg) || kindOf(pkg) == "path" || pkg.Data().PackageType() == "metapackage" {
		return nil, nil
	}
	record, ok, err := m.Store.Resolve(m.Dists.StoreKey(distOf(pkg)))
	if err != nil || !ok {
		return nil, err
	}
	// A hardlink check that found a project's edit removes the index but leaves the key's record.
	entry, found, err := m.Store.Entry(record.Index)
	if err != nil || !found {
		return nil, err
	}
	return entry, nil
}

// StoreMode is how this install puts store files into the project by default.
func (m *Manager) StoreMode() store.Mode { return m.mode() }

func (m *Manager) mode() store.Mode {
	if m.Mode != "" {
		return m.Mode
	}
	if m.Store == nil {
		return store.CloneOrCopy()
	}
	m.autoOnce.Do(func() { m.auto = m.Store.Auto(m.VendorDir) })
	return m.auto
}

// linkable checks a store entry before its files are hardlinked. A file changed through a project that
// linked it is repaired when only its mode or time moved; when its content changed, the store drops it and
// the package is fetched again.
func (m *Manager) linkable(pkg packages.Interface, entry *store.Entry) (*store.Entry, error) {
	check, err := m.Store.CheckLinkable(entry, m.Workers)
	if err != nil {
		return nil, err
	}
	if check.Repaired > 0 {
		m.IO.WriteErrorAt(ui.Verbose, fmt.Sprintf("    Restored the mode and time of %d store files of %s that a project changed", check.Repaired, pkg.PrettyName()))
	}
	if !check.Evicted {
		return entry, nil
	}
	m.IO.Notify(ui.Normal, ui.Warning("    <warning>A project changed "+pkg.PrettyName()+"'s files in Pico's store through a hardlink; fetching it again</warning>",
		ui.Escape(pkg.PrettyName()+" changed in the store"), "A project edited its files through a hardlink, so Pico fetches it again."))
	entry, _, err = m.Dists.Fetch(m.context(), m.Store, distOf(pkg), m.integrityOf(pkg))
	return entry, err
}

// staged fills a staging directory and swaps it in for path, keeping what path held until the
// operation is recorded.
func (m *Manager) staged(path string, fill func(stage string) error) error {
	stage, err := m.tx.stage()
	if err != nil {
		return err
	}
	if err := fill(stage); err != nil {
		_ = removePath(stage)
		return err
	}
	return m.tx.swap(stage, path)
}

// updateCode is LibraryInstaller::updateCode with DownloadManager::update: the same downloader updates
// in place (git) or replaces the files (dist and path), and a change of downloader removes then installs.
func (m *Manager) updateCode(op resolve.UpdateOperation) error {
	initial, target := op.Initial, op.Target
	initialPath, _ := m.InstallPath(initial)
	targetPath, _ := m.InstallPath(target)
	if initialPath != targetPath {
		if strings.HasPrefix(initialPath, targetPath) || strings.HasPrefix(targetPath, initialPath) {
			if err := m.removeCode(initial, m.basePath(initial), true); err != nil {
				return err
			}
			return m.installCode(target, targetPath, true)
		}
		if err := m.tx.move(initialPath, targetPath); err != nil {
			return err
		}
	}
	initialKind, targetKind := kindOf(initial), kindOf(target)
	// A patched checkout is cloned again rather than updated in place, so a patch that fails leaves the
	// previous version as it was, and the old patches are not taken for local changes.
	if initialKind != targetKind || (isSource(target) && (m.patchDigest(target) != "" || m.carriesPatches(initial))) {
		if err := m.removeCode(initial, targetPath, true); err != nil {
			return err
		}
		return m.installCode(target, targetPath, true)
	}
	if isSource(target) {
		return m.updateSource(op, targetPath)
	}
	switch targetKind {
	case "path":
		appendix, err := m.path.appendix(target, targetPath)
		if err != nil {
			return err
		}
		m.showOperation(op, appendix)
		return m.installCode(target, targetPath, false)
	}
	m.showOperation(op, archiveAppendix(target))
	return m.installCode(target, targetPath, false)
}

// updateSource updates a VCS checkout in place, keeping local changes as Composer does.
func (m *Manager) updateSource(op resolve.UpdateOperation, path string) error {
	ctx := m.context()
	source := m.source(kindOf(op.Target))
	initial, target := sourceOf(op.Initial), sourceOf(op.Target)
	target.UpdateLine = op.Show(false)
	if err := source.Prepare(ctx, "update", target, path); err != nil {
		return err
	}
	if err := source.Update(ctx, initial, target, path); err != nil {
		return err
	}
	return source.Cleanup(ctx, "update", path)
}

// removeCode is DownloadManager::remove. The files move to the transaction area and go once the
// operation is recorded.
func (m *Manager) removeCode(pkg packages.Interface, path string, output bool) error {
	if kindOf(pkg) == "path" && m.path.present(pkg, path) {
		return m.path.remove(pkg, path, output)
	}
	// Pico's own patches are not local changes to ask about.
	if source := m.source(kindOf(pkg)); isSource(pkg) && source != nil && !m.carriesPatches(pkg) {
		if err := source.Prepare(m.context(), "uninstall", sourceOf(pkg), path); err != nil {
			return err
		}
	}
	if output {
		m.showOperation(resolve.UninstallOperation{Package: pkg}, "")
	}
	return m.tx.discard(path)
}
