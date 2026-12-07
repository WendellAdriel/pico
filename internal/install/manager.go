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
	"runtime"
	"strings"
	"sync"

	"github.com/WendellAdriel/pico/internal/binary"
	"github.com/WendellAdriel/pico/internal/download"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/store"
	"github.com/WendellAdriel/pico/internal/transport"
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

// downloadJobs is how many packages are fetched and unpacked at once. The transport keeps HTTP requests to
// COMPOSER_MAX_PARALLEL_HTTP, so this only bounds the unpacking, which is disk and CPU work. Past 16, more
// jobs on a many-core machine add memory and no speed.
var downloadJobs = min(max(12, 2*runtime.GOMAXPROCS(0)), 16)

// downloadAll fetches every operation's package before any changes, as Composer queues all downloads
// first. Downloads run in parallel, and the first failure in operation order is returned.
func (m *Manager) downloadAll(local resolve.LocalRepository, operations []resolve.Operation) error {
	// A plugin's installer answers install paths in the plugin host, which takes one call at a time, so
	// they are cached here before the downloads run in parallel.
	for _, operation := range operations {
		if operation.Type() != "install" && operation.Type() != "update" {
			continue
		}
		target, _ := targetOf(operation)
		if _, err := m.InstallPath(target); err != nil {
			return err
		}
	}
	operations = m.fetchStored(operations)
	errs := make([]error, len(operations))
	slots := make(chan struct{}, downloadJobs)
	var wg sync.WaitGroup
	// Each download announces itself after the one before it, as Composer's loop does.
	var previous <-chan struct{}
	for i, operation := range operations {
		announced := make(chan struct{})
		done := sync.OnceFunc(func() { close(announced) })
		wait := previous
		ctx := download.WithTurn(m.context(), wait, done)
		previous = announced
		wg.Go(func() {
			defer done()
			// Waiting before taking a slot keeps a slot from going to a download that cannot announce yet.
			if wait != nil {
				select {
				case <-wait:
				case <-ctx.Done():
				}
			}
			slots <- struct{}{}
			defer func() { <-slots }()
			errs[i] = m.download(ctx, local, operation)
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) prepare() error {
	m.prepareDownloads()
	if m.DownloadOnly {
		return nil
	}
	if err := os.MkdirAll(m.VendorDir, 0o777); err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(m.VendorDir)
	if err != nil {
		return err
	}
	m.VendorDir = real
	m.tx, err = openTransaction(filepath.Join(m.VendorDir, "composer"))
	if err != nil || len(m.held) > 0 {
		return err
	}
	// Files an interrupted reinstall held are no longer needed.
	return os.RemoveAll(m.heldDir())
}

// prepareDownloads sets up what fetching packages needs, without touching vendor/.
func (m *Manager) prepareDownloads() {
	if m.Getenv == nil {
		m.Getenv = os.LookupEnv
	}
	if m.Workers < 1 {
		m.Workers = 1
	}
	m.path = &pathDownloader{io: m.IO, cwd: m.Cwd, getenv: m.Getenv}
	m.Entries = map[string]*store.Entry{}
	m.prepared = map[string]string{}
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

// download is the download half of downloadAndExecuteBatch for one install or update.
func (m *Manager) download(ctx context.Context, local resolve.LocalRepository, operation resolve.Operation) error {
	pkg, sources, err := m.sourcesOf(operation)
	if pkg == nil || err != nil {
		return err
	}
	return download.WithFallback(sources, pkg.PrettyName(), m.IO, func(source string) error {
		pkg.Data().InstallationSource = &source
		return m.fetch(ctx, pkg)
	})
}

// sourcesOf is the package an operation downloads and the sources to try in order, or a nil package
// when it downloads nothing.
func (m *Manager) sourcesOf(operation resolve.Operation) (packages.Interface, []string, error) {
	if operation.Type() != "install" && operation.Type() != "update" {
		return nil, nil, nil
	}
	pkg, initial := targetOf(operation)
	if pkg.Data().PackageType() == "metapackage" {
		return nil, nil, nil
	}
	var previous *download.Previous
	if initial != nil {
		previous = &download.Previous{Source: stringOf(initial.Data().InstallationSource), Dev: initial.IsDev()}
	}
	data := pkg.Data()
	candidate := download.Candidate{Name: pkg.Name(), Version: pkg.Version(), SourceType: stringOf(data.SourceType), DistType: stringOf(data.DistType), Dev: pkg.IsDev()}
	sources, err := download.InstallSources(candidate, previous, m.PreferredInstall)
	return pkg, sources, err
}

// fetchStored takes the archives the store already holds, in parallel, and returns the operations left
// to download. A store hit announces nothing, so it needn't wait for the downloads before it.
func (m *Manager) fetchStored(operations []resolve.Operation) []resolve.Operation {
	stored := make([]bool, len(operations))
	slots := make(chan struct{}, downloadJobs)
	ctx := download.StoreOnly(m.context())
	var wg sync.WaitGroup
	for i, operation := range operations {
		pkg, sources, err := m.sourcesOf(operation)
		if pkg == nil || err != nil || sources[0] != "dist" || m.Store == nil || m.Dists == nil {
			continue
		}
		dist := "dist"
		pkg.Data().InstallationSource = &dist
		if kindOf(pkg) == "path" || isSource(pkg) {
			continue
		}
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			stored[i] = m.fetch(ctx, pkg) == nil
		})
	}
	wg.Wait()
	var rest []resolve.Operation
	for i, operation := range operations {
		if !stored[i] {
			rest = append(rest, operation)
		}
	}
	return rest
}

func (m *Manager) fetch(ctx context.Context, pkg packages.Interface) error {
	path, _ := m.InstallPath(pkg)
	if isSource(pkg) {
		source := m.source(kindOf(pkg))
		if source == nil {
			return fmt.Errorf("Unknown downloader type: %s. Available types: git, svn, fossil, hg, perforce, zip, rar, tar, gzip, xz, phar, file, path.", stringOf(pkg.Data().SourceType))
		}
		// VCS commands share mirrors in the VCS cache, so they run one at a time.
		m.sourceMu.Lock()
		defer m.sourceMu.Unlock()
		return source.Download(ctx, sourceOf(pkg))
	}
	if kindOf(pkg) == "path" {
		return m.path.check(pkg, path)
	}
	if m.Store == nil || m.Dists == nil {
		return errors.New("dist installs are not configured")
	}
	entry, fetched, err := m.Dists.Fetch(ctx, m.Store, distOf(pkg), m.integrityOf(pkg))
	if err != nil {
		return err
	}
	m.entriesMu.Lock()
	fromStore := fetched.FromStore && !m.downloadedEarly[pkg.Name()]
	m.entriesMu.Unlock()
	m.IO.Emit(ui.Event{Kind: ui.EventFetched, Row: ui.PackageRow{Name: pkg.PrettyName()}, FromStore: fromStore})
	if m.modeFor(pkg) == store.Hardlink {
		if entry, err = m.linkable(pkg, entry); err != nil {
			return err
		}
	}
	if err := m.prestage(pkg, entry); err != nil {
		return err
	}
	m.entriesMu.Lock()
	defer m.entriesMu.Unlock()
	m.Entries[pkg.Name()] = entry
	return nil
}

// kindOf names the downloader for the package's installation source: the VCS type for a source
// install, or the dist type, such as path or an archive from the store.
func kindOf(pkg packages.Interface) string {
	data := pkg.Data()
	if isSource(pkg) {
		return stringOf(data.SourceType)
	}
	return stringOf(data.DistType)
}

// isSource reports a package installed from its VCS source.
func isSource(pkg packages.Interface) bool {
	return stringOf(pkg.Data().InstallationSource) == "source"
}

// source is the downloader for a VCS type, nil when Pico has none.
func (m *Manager) source(kind string) vcs.SourceDownloader {
	if kind == "git" {
		if m.Git == nil {
			return nil
		}
		return m.Git
	}
	return m.Sources[kind]
}

// PluginInstaller is the plugin side of PluginInstaller: Pico places the files, the host runs the plugin.
type PluginInstaller interface {
	// Prepare fails early for a plugin the user does not allow, as PluginInstaller::prepare does.
	Prepare(pkg packages.Interface) error
	// Activate registers a plugin package once it is installed.
	Activate(local resolve.LocalRepository, pkg packages.Interface) error
	// Deactivate deactivates the version an update replaces.
	Deactivate(pkg packages.Interface) error
	// Uninstall tells a plugin it is being removed.
	Uninstall(pkg packages.Interface) error
}

// CustomInstaller is an installer a plugin added, as InstallationManager::addInstaller registers it.
type CustomInstaller interface {
	// Handles reports whether a plugin's installer supports the package's type.
	Handles(pkg packages.Interface) (bool, error)
	// InstallPath is the installer's getInstallPath.
	InstallPath(pkg packages.Interface) (string, error)
	// Run runs an operation through the installer. Its file work calls back to steps.
	Run(local resolve.LocalRepository, operation resolve.Operation, steps CustomSteps) error
}

// CustomSteps are DownloadManager's file steps, which Pico performs for a plugin's installer.
type CustomSteps interface {
	Install(pkg packages.Interface, path string) error
	Update(initial, target packages.Interface, path string) error
	Remove(pkg packages.Interface, path string) error
	InstallBinaries(pkg packages.Interface, path string) error
	RemoveBinaries(pkg packages.Interface) error
}

// custom reports whether a plugin's installer handles pkg. PluginInstaller and MetapackageInstaller keep
// their types, so a plugin can only take over the types LibraryInstaller would install.
func (m *Manager) custom(pkg packages.Interface) (bool, error) {
	if m.Custom == nil || isPluginPackage(pkg) || pkg.Data().PackageType() == "metapackage" {
		return false, nil
	}
	return m.Custom.Handles(pkg)
}

// customOperation reports whether a plugin's installer runs an operation. An update whose initial
// package a plugin's installer placed goes through it too, as InstallationManager lets it remove that.
func (m *Manager) customOperation(operation resolve.Operation) (bool, error) {
	target, initial := targetOf(operation)
	for _, pkg := range []packages.Interface{target, initial} {
		if pkg == nil {
			continue
		}
		if custom, err := m.custom(pkg); err != nil || custom {
			return custom, err
		}
	}
	return false, nil
}

// runCustom runs an operation through a plugin's installer and records it in the installed repository,
// as the installer does in Composer's own repository.
func (m *Manager) runCustom(local resolve.LocalRepository, operation resolve.Operation) error {
	if err := m.Custom.Run(local, operation, customSteps{m}); err != nil {
		return err
	}
	switch op := operation.(type) {
	case resolve.InstallOperation:
		m.markForNotification(op.Package)
		return addIfMissing(local, op.Package)
	case resolve.UpdateOperation:
		if op.Initial.Data().PackageType() == op.Target.Data().PackageType() {
			m.markForNotification(op.Target)
		}
		if err := local.RemovePackage(op.Initial); err != nil {
			return err
		}
		return addIfMissing(local, op.Target)
	case resolve.UninstallOperation:
		return local.RemovePackage(op.Package)
	}
	return nil
}

// customSteps places files where a plugin's installer asks, with Pico's downloads and store.
type customSteps struct{ m *Manager }

func (s customSteps) Install(pkg packages.Interface, path string) error {
	return s.m.installCode(pkg, s.m.absolute(path), true)
}

func (s customSteps) Update(initial, target packages.Interface, path string) error {
	return s.m.updateCode(resolve.UpdateOperation{Initial: initial, Target: target})
}

func (s customSteps) Remove(pkg packages.Interface, path string) error {
	return s.m.removeCode(pkg, s.m.absolute(path), true)
}

func (s customSteps) InstallBinaries(pkg packages.Interface, path string) error {
	return s.m.Binaries.Install(pkg, s.m.absolute(path), true)
}

func (s customSteps) RemoveBinaries(pkg packages.Interface) error {
	return s.m.Binaries.Remove(pkg)
}

func (m *Manager) absolute(path string) string {
	path = strings.TrimRight(filepath.ToSlash(path), "/")
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.ToSlash(filepath.Join(m.Cwd, path))
}

// isPluginPackage reports whether PluginInstaller installs pkg.
func isPluginPackage(pkg packages.Interface) bool {
	kind := pkg.Data().PackageType()
	return kind == "composer-plugin" || kind == "composer-installer"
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
	if has, _ := local.HasPackage(pkg); has && !readable(path) {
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

// addIfMissing adds a clone, as Composer's installers do, so the package can stay in its own repository.
func addIfMissing(local resolve.LocalRepository, pkg packages.Interface) error {
	if has, _ := local.HasPackage(pkg); has {
		return nil
	}
	return local.AddPackage(packages.Clone(pkg))
}

// archiveAppendix is ArchiveDownloader's ": Extracting archive". Other dist types print nothing more.
func archiveAppendix(pkg packages.Interface) string {
	switch stringOf(pkg.Data().DistType) {
	case "zip", "tar", "gzip", "xz", "phar", "rar":
		return ": Extracting archive"
	}
	return ""
}

func readable(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func distOf(pkg packages.Interface) download.Dist {
	data := pkg.Data()
	return download.Dist{
		Name: pkg.Name(), PrettyVersion: resolve.FullPrettyVersion(pkg, true, resolve.DisplaySourceRefIfDev), Type: stringOf(data.DistType), URL: stringOf(data.DistURL),
		URLs: data.DistURLs(), Reference: stringOf(data.DistReference), Shasum: stringOf(data.DistSha1Checksum),
		Options: transport.OptionsFrom(data.TransportOptions), Package: pkg,
	}
}

func sourceOf(pkg packages.Interface) vcs.SourcePackage {
	data := pkg.Data()
	singleUse := false
	if options := data.TransportOptions; options != nil {
		if git, ok := options.GetString("git"); ok {
			if gitOptions, ok := git.(interface{ GetString(string) (any, bool) }); ok {
				value, _ := gitOptions.GetString("single_use_clone")
				singleUse = value == true
			}
		}
	}
	return vcs.SourcePackage{
		Name: pkg.Name(), PrettyName: pkg.PrettyName(), PrettyVersion: pkg.PrettyVersion(),
		FullPrettyVersion: resolve.FullPrettyVersion(pkg, true, resolve.DisplaySourceRefIfDev), Dev: pkg.IsDev(),
		URLs: data.SourceURLs(), SourceURL: stringOf(data.SourceURL), Reference: stringOf(data.SourceReference),
		SingleUseClone: singleUse, NoSvnAuthCache: noSvnAuthCache(pkg),
	}
}

// noSvnAuthCache is the package's VCS repository setting svn-cache-credentials to false.
func noSvnAuthCache(pkg packages.Interface) bool {
	repo, ok := pkg.Repository().(*repository.VCS)
	if !ok {
		return false
	}
	value, set := repo.Config().GetString("svn-cache-credentials")
	return set && !phpjson.Truthy(value)
}

func stringOf(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// showOperation reports a package operation with its appendix, such as ": Extracting archive".
func (m *Manager) showOperation(op resolve.Operation, appendix string) {
	m.IO.Emit(operationEvent(op, appendix))
}

// operationEvent is Composer's line for op and the panel row with the appendix as its note.
func operationEvent(op resolve.Operation, appendix string) ui.Event {
	row := resolve.OperationRow(op, false)
	row.Note = strings.TrimPrefix(strings.TrimPrefix(appendix, ": "), ", ")
	return ui.Event{Kind: ui.EventPackageOperation, Text: "  - " + op.Show(false) + appendix, Row: row}
}
