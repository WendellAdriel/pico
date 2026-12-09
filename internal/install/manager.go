// Package install runs a transaction's operations on vendor/, as Composer's InstallationManager does with
// its library and metapackage installers and the DownloadManager. Package directories are prepared in a
// staging area and renamed into place, so a failed operation leaves the previous package intact.
package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/WendellAdriel/pico/internal/binary"
	"github.com/WendellAdriel/pico/internal/download"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/store"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/vcs"
)

// Manager implements resolve.Executor and repository.InstallPaths.
type Manager struct {
	Ctx context.Context
	IO  *ui.IO
	// VendorDir and Cwd are absolute.
	VendorDir string
	Cwd       string
	Getenv    func(string) (string, bool)
	Binaries  *binary.Installer
	// PreferredInstall is the preferred-install setting: "auto", "source", "dist" or a pattern map.
	PreferredInstall any
	// Store, Dists and Workers serve dist installs. The caller holds the store's shared lock.
	Store   *store.Store
	Dists   *download.Downloader
	Workers int
	// Mode is how store files reach vendor/. Empty picks Store.Auto's mode for vendor/ on first use.
	Mode     store.Mode
	auto     store.Mode
	autoOnce sync.Once
	// Git serves git source installs, and Sources the other VCS types by source type.
	Git     *vcs.GitDownloader
	Sources map[string]vcs.SourceDownloader
	// Integrity is the lock's integrity value for each package name, checked when that locked version's
	// dist is fetched.
	Integrity map[string]Integrity
	// DownloadOnly fetches every package and changes nothing in vendor/, as --download-only does.
	DownloadOnly bool
	// Offline reads package files only from what this machine has, as install --offline does.
	Offline bool
	// Events dispatches the package events around the operations; nil dispatches none.
	Events resolve.Events
	// Patches applies the project's patches; nil when it has none.
	Patches Patcher
	// Plugins activates plugin packages as PluginInstaller does; nil installs them as plain packages.
	Plugins PluginInstaller
	// Custom runs the packages whose type an installer from a plugin supports; nil when no plugin added one.
	Custom CustomInstaller
	// KeepPatches leaves the patches already on installed packages alone, as --no-plugins does.
	KeepPatches bool
	// Hold keeps the files of the packages uninstalls remove until Restore or Release, so reinstall can put
	// back a package whose install then fails.
	Hold bool
	// Detach hands notify-on-install's POSTs to another process and reports whether it took them. Nil
	// sends them from this one.
	Detach func([]Notification) bool

	// Entries are the store entries of the dists this run fetched, by package name.
	Entries map[string]*store.Entry

	path *pathDownloader
	tx   *transaction
	// Written maps the install path of each package this run materialized from the store to its entry.
	Written map[string]*store.Entry
	// prepared holds the staging directory materialized ahead for each package, by name.
	prepared   map[string]string
	preparedMu sync.Mutex
	// unrecorded is set while installed.json lacks operations that ran.
	unrecorded bool
	// patches records which packages' files carry which patches.
	patches *patchState
	held    []heldPackage
	notify  notifications
	// downloadedEarly names the packages Manifest downloaded, which the download step then finds stored.
	downloadedEarly map[string]bool
	// sourceMu runs VCS downloads one at a time, and entriesMu guards Entries and downloadedEarly while
	// downloads run.
	sourceMu, entriesMu sync.Mutex
}

// InstallPath is LibraryInstaller::getInstallPath, or "" for a metapackage, which has no files.
func (m *Manager) InstallPath(pkg packages.Interface) (string, error) {
	if pkg.Data().PackageType() == "metapackage" {
		return "", nil
	}
	if custom, err := m.custom(pkg); err != nil || custom {
		if err != nil {
			return "", err
		}
		path, err := m.Custom.InstallPath(pkg)
		if err != nil {
			return "", err
		}
		return m.absolute(path), nil
	}
	path := m.VendorDir + "/" + pkg.PrettyName()
	if target := pkg.Data().CleanTargetDir(); target != nil && *target != "" {
		path += "/" + *target
	}
	return path, nil
}

// basePath is getPackageBasePath: the install path without the target-dir.
func (m *Manager) basePath(pkg packages.Interface) string {
	return m.VendorDir + "/" + pkg.PrettyName()
}

func (m *Manager) context() context.Context {
	if m.Ctx == nil {
		return context.Background()
	}
	return m.Ctx
}

// writer is the installed repository write that follows each operation.
type writer interface {
	Write(devMode bool, paths repository.InstallPaths, cwd string) error
}

// Execute is InstallationManager::execute: every download first, so a network failure changes nothing,
// then each operation in order with installed.json written after it.
func (m *Manager) Execute(local resolve.LocalRepository, operations []resolve.Operation, devMode bool) (err error) {
	if err := m.prepare(); err != nil {
		return err
	}
	if m.DownloadOnly {
		return m.downloadAll(local, operations)
	}
	defer func() { err = errors.Join(err, m.tx.close()) }()
	if m.patches, err = loadPatchState(m.VendorDir); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, m.patches.save()) }()
	if err := m.downloadAll(local, operations); err != nil {
		return err
	}
	failed := func(err error) error {
		// Composer writes after each operation, so the ones before a failed one stay recorded.
		if m.unrecorded && !m.tx.pending() {
			return errors.Join(err, m.write(local, devMode))
		}
		return err
	}
	// As executeBatch does, each operation starts right after its pre event and the post events follow the batch.
	for _, batch := range executeBatches(operations) {
		for _, operation := range batch {
			if err := m.packageEvent("pre", local, operations, operation, devMode); err != nil {
				return failed(err)
			}
			if err := m.execute(local, operation, devMode); err != nil {
				return failed(err)
			}
		}
		for _, operation := range batch {
			if err := m.packageEvent("post", local, operations, operation, devMode); err != nil {
				return failed(err)
			}
		}
	}
	if err := m.write(local, devMode); err != nil {
		return err
	}
	return m.repatch(local, operations, devMode)
}

// Uninstall removes one installed package apart from the operations, as an installer's uninstall does when
// a plugin calls it. No package events run.
func (m *Manager) Uninstall(local resolve.LocalRepository, pkg packages.Interface, devMode bool) (err error) {
	if err := m.prepare(); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, m.tx.close()) }()
	if m.patches, err = loadPatchState(m.VendorDir); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, m.patches.save()) }()
	return m.execute(local, resolve.UninstallOperation{Package: pkg}, devMode)
}

// executeBatches splits the operations as executeBatch does: each plugin and installer package alone, so
// its package events come before those of the packages after it.
func executeBatches(operations []resolve.Operation) [][]resolve.Operation {
	var batches [][]resolve.Operation
	var batch []resolve.Operation
	for _, operation := range operations {
		if t := operation.Type(); t == "install" || t == "update" {
			pkg, _ := targetOf(operation)
			if kind := pkg.Data().PackageType(); kind == "composer-plugin" || kind == "composer-installer" {
				if len(batch) > 0 {
					batches = append(batches, batch)
				}
				batches = append(batches, []resolve.Operation{operation})
				batch = nil
				continue
			}
		}
		batch = append(batch, operation)
	}
	if len(batch) > 0 {
		batches = append(batches, batch)
	}
	return batches
}

// packageEvent dispatches pre-package-install and the like for an operation that changes files.
func (m *Manager) packageEvent(when string, local resolve.LocalRepository, all []resolve.Operation, operation resolve.Operation, devMode bool) error {
	if t := operation.Type(); m.Events != nil && (t == "install" || t == "update" || t == "uninstall") {
		return m.Events.Package(when+"-package-"+t, devMode, local, all, operation)
	}
	return nil
}

// Place is DownloadManager's download and install of one package into dir, outside vendor/, as archive
// does: dir must not exist yet. A dist is copied out of the store, a git source cloned, a path package
// linked or mirrored. No package events run and no patches apply.
func (m *Manager) Place(pkg packages.Interface, dir string) error {
	m.prepareDownloads()
	if m.Mode == "" || m.Mode == store.Hardlink {
		m.Mode = store.CloneOrCopy()
	}
	if err := m.download(m.context(), nil, resolve.InstallOperation{Package: pkg}); err != nil {
		return err
	}
	if isSource(pkg) {
		return m.source(kindOf(pkg)).Install(m.context(), sourceOf(pkg), dir)
	}
	if kindOf(pkg) == "path" {
		return m.path.install(pkg, dir, dir, true)
	}
	m.showOperation(resolve.InstallOperation{Package: pkg}, archiveAppendix(pkg))
	entry := m.Entries[pkg.Name()]
	if entry == nil {
		return fmt.Errorf("%s was not downloaded", pkg.PrettyName())
	}
	_, err := m.Store.Materialize(entry, dir, m.Mode, m.Workers)
	return err
}

func (m *Manager) write(local resolve.LocalRepository, devMode bool) error {
	if w, ok := local.(writer); ok {
		if err := w.Write(devMode, m, m.Cwd); err != nil {
			return err
		}
	}
	m.unrecorded = false
	if err := m.keepHeld(); err != nil {
		return err
	}
	return m.tx.commit()
}

func targetOf(operation resolve.Operation) (target, initial packages.Interface) {
	switch op := operation.(type) {
	case resolve.InstallOperation:
		return op.Package, nil
	case resolve.UpdateOperation:
		return op.Target, op.Initial
	case resolve.UninstallOperation:
		return op.Package, nil
	}
	return nil, nil
}

func (m *Manager) absolute(path string) string {
	path = strings.TrimRight(filepath.ToSlash(path), "/")
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.ToSlash(filepath.Join(m.Cwd, path))
}

func (m *Manager) execute(local resolve.LocalRepository, operation resolve.Operation, devMode bool) error {
	// An update or removal moves files aside, and a failure restores them, so what ran before is recorded first.
	if t := operation.Type(); m.unrecorded && (t == "update" || t == "uninstall") {
		if err := m.write(local, devMode); err != nil {
			return err
		}
	}
	if t := operation.Type(); m.Plugins != nil && (t == "install" || t == "update") {
		if pkg, _ := targetOf(operation); isPluginPackage(pkg) {
			if err := m.Plugins.Prepare(pkg); err != nil {
				return m.failed(operation, err)
			}
		}
	}
	if custom, err := m.customOperation(operation); err != nil || custom {
		if err == nil {
			err = m.runCustom(local, operation)
		}
		if err != nil {
			return m.failed(operation, err)
		}
		return m.write(local, devMode)
	}
	var err error
	switch op := operation.(type) {
	case resolve.MarkAliasInstalledOperation:
		m.IO.WriteErrorAt(ui.Debug, "  - "+op.Show(false))
		return addIfMissing(local, op.Package)
	case resolve.MarkAliasUninstalledOperation:
		m.IO.WriteErrorAt(ui.Debug, "  - "+op.Show(false))
		return local.RemovePackage(op.Package)
	case resolve.InstallOperation:
		err = m.install(local, op.Package)
		if err == nil && m.Plugins != nil && isPluginPackage(op.Package) {
			err = m.activate(local, op.Package)
		}
		m.markForNotification(op.Package)
	case resolve.UpdateOperation:
		if m.Plugins != nil && isPluginPackage(op.Initial) && op.Initial.Data().PackageType() != op.Target.Data().PackageType() {
			if err = m.Plugins.Uninstall(op.Initial); err != nil {
				break
			}
		}
		err = m.update(local, op)
		if err == nil && m.Plugins != nil && isPluginPackage(op.Target) {
			if op.Initial.Data().PackageType() == op.Target.Data().PackageType() {
				err = m.Plugins.Deactivate(op.Initial)
			}
			if err == nil {
				err = m.activate(local, op.Target)
			}
		}
		// Composer marks an update only when the package type stays the same.
		if op.Initial.Data().PackageType() == op.Target.Data().PackageType() {
			m.markForNotification(op.Target)
		}
	case resolve.UninstallOperation:
		m.hold(op.Package)
		if m.Plugins != nil && isPluginPackage(op.Package) {
			if err = m.Plugins.Uninstall(op.Package); err != nil {
				break
			}
		}
		err = m.uninstall(local, op.Package)
	default:
		return nil
	}
	if err != nil {
		return m.failed(operation, err)
	}
	m.recordPatches(operation)
	// installed.json must record an operation before what it moved aside is deleted. One that only added
	// files is recorded with the rest at the end: after a crash, the next run installs it again.
	if !m.tx.pending() {
		m.unrecorded = true
		return nil
	}
	return m.write(local, devMode)
}

// failed reports a failed operation as executeBatch does.
func (m *Manager) failed(operation resolve.Operation, err error) error {
	pkg, _ := targetOf(operation)
	label := strings.ToUpper(operation.Type()[:1]) + operation.Type()[1:]
	if m.IO.DrawsCards() {
		// One card says what failed: the error's own, or this title with the error as its body.
		var carded ui.Carded
		if errors.As(err, &carded) {
			return err
		}
		return ui.Explain(err, ui.Card{Tone: ui.ToneError, Title: ui.Escape(label + " of " + pkg.PrettyName() + " failed"), Body: []string{ui.Escape(err.Error())}})
	}
	m.IO.Notify(ui.Normal, ui.Failure("    <error>"+label+" of "+pkg.PrettyName()+" failed</error>", ui.Escape(label+" of "+pkg.PrettyName()+" failed")))
	return err
}

// activate registers a plugin Pico just placed. A plugin that fails to start is removed again, as
// PluginInstaller::rollbackInstall does.
func (m *Manager) activate(local resolve.LocalRepository, pkg packages.Interface) error {
	err := m.Plugins.Activate(local, pkg)
	if err == nil {
		return nil
	}
	m.IO.Notify(ui.Normal, ui.Failure("Plugin initialization failed ("+err.Error()+"), uninstalling plugin",
		ui.Escape(pkg.PrettyName()+" failed to start"), "Pico removes it again."))
	return errors.Join(err, m.uninstall(local, pkg))
}

func (m *Manager) install(local resolve.LocalRepository, pkg packages.Interface) error {
	if pkg.Data().PackageType() == "metapackage" {
		m.showOperation(resolve.InstallOperation{Package: pkg}, "")
		return addIfMissing(local, pkg)
	}
	path, _ := m.InstallPath(pkg)
	if has, _ := local.HasPackage(pkg); has && !fsutil.Exists(path) {
		if err := m.Binaries.Remove(pkg); err != nil {
			return err
		}
	}
	if err := m.installCode(pkg, path, true); err != nil {
		return err
	}
	if err := m.Binaries.Install(pkg, path, true); err != nil {
		return err
	}
	return addIfMissing(local, pkg)
}

func (m *Manager) update(local resolve.LocalRepository, op resolve.UpdateOperation) error {
	initial, target := op.Initial, op.Target
	if initial.Data().PackageType() != target.Data().PackageType() {
		if err := m.uninstall(local, initial); err != nil {
			return err
		}
		return m.install(local, target)
	}
	if target.Data().PackageType() == "metapackage" {
		m.showOperation(op, "")
		if err := local.RemovePackage(initial); err != nil {
			return err
		}
		return addIfMissing(local, target)
	}
	if has, _ := local.HasPackage(initial); !has {
		return fmt.Errorf("Package is not installed: %s", initial.PrettyName())
	}
	if err := m.Binaries.Remove(initial); err != nil {
		return err
	}
	if err := m.updateCode(op); err != nil {
		return err
	}
	path, _ := m.InstallPath(target)
	if err := m.Binaries.Install(target, path, true); err != nil {
		return err
	}
	if err := local.RemovePackage(initial); err != nil {
		return err
	}
	return addIfMissing(local, target)
}

func (m *Manager) uninstall(local resolve.LocalRepository, pkg packages.Interface) error {
	if has, _ := local.HasPackage(pkg); !has {
		return fmt.Errorf("Package is not installed: %s", pkg.PrettyName())
	}
	if pkg.Data().PackageType() == "metapackage" {
		m.showOperation(resolve.UninstallOperation{Package: pkg}, "")
		return local.RemovePackage(pkg)
	}
	if err := m.removeCode(pkg, m.basePath(pkg), true); err != nil {
		return err
	}
	if err := m.Binaries.Remove(pkg); err != nil {
		return err
	}
	if err := local.RemovePackage(pkg); err != nil {
		return err
	}
	if strings.Contains(pkg.Name(), "/") {
		vendor := filepath.Dir(m.basePath(pkg))
		if entries, err := os.ReadDir(vendor); err == nil && len(entries) == 0 {
			_ = os.Remove(vendor)
		}
	}
	return nil
}

// addIfMissing adds a clone, as Composer's installers do, so the package can stay in its own repository.
func addIfMissing(local resolve.LocalRepository, pkg packages.Interface) error {
	if has, _ := local.HasPackage(pkg); has {
		return nil
	}
	return local.AddPackage(packages.Clone(pkg))
}
