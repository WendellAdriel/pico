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
	// Git serves source installs.
	Git *vcs.GitDownloader
	// Integrity is the lock's integrity value for each package name, checked when that locked version's
	// dist is fetched.
	Integrity map[string]Integrity
	// DownloadOnly fetches every package and changes nothing in vendor/, as --download-only does.
	DownloadOnly bool
	// Events dispatches the package events around the operations; nil dispatches none.
	Events resolve.Events
	// Patches applies the project's patches; nil when it has none.
	Patches Patcher
	// KeepPatches leaves the patches already on installed packages alone, as --no-plugins does.
	KeepPatches bool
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
	notify  notifications
	// gitMu runs git downloads one at a time, and entriesMu guards Entries while downloads run.
	gitMu, entriesMu sync.Mutex
}

// InstallPath is LibraryInstaller::getInstallPath, or "" for a metapackage, which has no files.
func (m *Manager) InstallPath(pkg packages.Interface) (string, error) {
	if pkg.Data().PackageType() == "metapackage" {
		return "", nil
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
// COMPOSER_MAX_PARALLEL_HTTP, so this only bounds the unpacking, which is disk and CPU work.
var downloadJobs = max(12, 2*runtime.GOMAXPROCS(0))

// downloadAll fetches every operation's package before any changes, as Composer queues all downloads
// first. Downloads run in parallel, and the first failure in operation order is returned.
func (m *Manager) downloadAll(local resolve.LocalRepository, operations []resolve.Operation) error {
	errs := make([]error, len(operations))
	slots := make(chan struct{}, downloadJobs)
	var wg sync.WaitGroup
	for i, operation := range operations {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			errs[i] = m.download(local, operation)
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
	if m.Getenv == nil {
		m.Getenv = os.LookupEnv
	}
	if m.Workers < 1 {
		m.Workers = 1
	}
	m.path = &pathDownloader{io: m.IO, cwd: m.Cwd, getenv: m.Getenv}
	m.Entries = map[string]*store.Entry{}
	m.prepared = map[string]string{}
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
	m.VendorDir = filepath.ToSlash(real)
	if runtime.GOOS == "windows" {
		m.VendorDir = real
	}
	m.tx, err = openTransaction(filepath.Join(m.VendorDir, "composer"))
	return err
}

func (m *Manager) write(local resolve.LocalRepository, devMode bool) error {
	if w, ok := local.(writer); ok {
		if err := w.Write(devMode, m, m.Cwd); err != nil {
			return err
		}
	}
	m.unrecorded = false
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
func (m *Manager) download(local resolve.LocalRepository, operation resolve.Operation) error {
	if operation.Type() != "install" && operation.Type() != "update" {
		return nil
	}
	pkg, initial := targetOf(operation)
	if pkg.Data().PackageType() == "metapackage" {
		return nil
	}
	var previous *download.Previous
	if initial != nil {
		previous = &download.Previous{Source: stringOf(initial.Data().InstallationSource), Dev: initial.IsDev()}
	}
	data := pkg.Data()
	candidate := download.Candidate{Name: pkg.Name(), Version: pkg.Version(), SourceType: stringOf(data.SourceType), DistType: stringOf(data.DistType), Dev: pkg.IsDev()}
	sources, err := download.InstallSources(candidate, previous, m.PreferredInstall)
	if err != nil {
		return err
	}
	return download.WithFallback(sources, pkg.PrettyName(), m.IO, func(source string) error {
		data.InstallationSource = &source
		return m.fetch(pkg)
	})
}

func (m *Manager) fetch(pkg packages.Interface) error {
	path, _ := m.InstallPath(pkg)
	switch kindOf(pkg) {
	case "path":
		return m.path.check(pkg, path)
	case "git":
		if m.Git == nil {
			return errors.New("git source installs are not configured")
		}
		// Git commands share mirrors in the VCS cache, so they run one at a time.
		m.gitMu.Lock()
		defer m.gitMu.Unlock()
		return m.Git.Download(m.context(), sourceOf(pkg))
	case "source":
		return fmt.Errorf("Unknown downloader type: %s. Available types: git, path, zip, tar, gzip, xz, phar, rar.", stringOf(pkg.Data().SourceType))
	}
	if m.Store == nil || m.Dists == nil {
		return errors.New("dist installs are not configured")
	}
	entry, fetched, err := m.Dists.Fetch(m.context(), m.Store, distOf(pkg), m.integrityOf(pkg))
	if err != nil {
		return err
	}
	m.IO.Emit(ui.Event{Kind: ui.EventFetched, Row: ui.PackageRow{Name: pkg.PrettyName()}, FromStore: fetched.FromStore})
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

// kindOf names the downloader for the package's installation source: git, path, source for another
// VCS, or the dist type for an archive from the store.
func kindOf(pkg packages.Interface) string {
	data := pkg.Data()
	if stringOf(data.InstallationSource) == "source" {
		if stringOf(data.SourceType) == "git" {
			return "git"
		}
		return "source"
	}
	return stringOf(data.DistType)
}

func (m *Manager) execute(local resolve.LocalRepository, operation resolve.Operation, devMode bool) error {
	// An update or removal moves files aside, and a failure restores them, so what ran before is recorded first.
	if t := operation.Type(); m.unrecorded && (t == "update" || t == "uninstall") {
		if err := m.write(local, devMode); err != nil {
			return err
		}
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
		m.markForNotification(op.Package)
	case resolve.UpdateOperation:
		err = m.update(local, op)
		// Composer marks an update only when the package type stays the same.
		if op.Initial.Data().PackageType() == op.Target.Data().PackageType() {
			m.markForNotification(op.Target)
		}
	case resolve.UninstallOperation:
		err = m.uninstall(local, op.Package)
	default:
		return nil
	}
	if err != nil {
		pkg, _ := targetOf(operation)
		label := strings.ToUpper(operation.Type()[:1]) + operation.Type()[1:]
		m.IO.Notify(ui.Normal, ui.Failure("    <error>"+label+" of "+pkg.PrettyName()+" failed</error>", ui.Escape(label+" of "+pkg.PrettyName()+" failed")))
		return err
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
	switch kindOf(pkg) {
	case "path":
		if m.path.present(pkg, path) {
			return m.path.install(pkg, path, "", output)
		}
		return m.staged(path, func(stage string) error { return m.path.install(pkg, path, stage, output) })
	case "git":
		return m.staged(path, func(stage string) error {
			if err := m.Git.Install(m.context(), sourceOf(pkg), stage); err != nil {
				return err
			}
			return m.patch(pkg, stage)
		})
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
	if initialKind != targetKind || (targetKind == "git" && (m.patchDigest(target) != "" || m.carriesPatches(initial))) {
		if err := m.removeCode(initial, targetPath, true); err != nil {
			return err
		}
		return m.installCode(target, targetPath, true)
	}
	switch targetKind {
	case "git":
		return m.updateSource(op, targetPath)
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

// updateSource updates a git checkout in place, keeping local changes as Composer does.
func (m *Manager) updateSource(op resolve.UpdateOperation, path string) error {
	ctx := m.context()
	initial, target := sourceOf(op.Initial), sourceOf(op.Target)
	target.UpdateLine = op.Show(false)
	if err := m.Git.Prepare(ctx, "update", target, path); err != nil {
		return err
	}
	if err := m.Git.Update(ctx, initial, target, path); err != nil {
		return err
	}
	return m.Git.Cleanup(ctx, "update", path)
}

// removeCode is DownloadManager::remove. The files move to the transaction area and go once the
// operation is recorded.
func (m *Manager) removeCode(pkg packages.Interface, path string, output bool) error {
	switch kindOf(pkg) {
	case "path":
		if isJunction(path) || m.path.present(pkg, path) {
			return m.path.remove(pkg, path, output)
		}
	case "git":
		// Pico's own patches are not local changes to ask about.
		if m.carriesPatches(pkg) {
			break
		}
		if err := m.Git.Prepare(m.context(), "uninstall", sourceOf(pkg), path); err != nil {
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
	return err == nil || isJunction(path)
}

func distOf(pkg packages.Interface) download.Dist {
	data := pkg.Data()
	return download.Dist{
		Name: pkg.Name(), PrettyVersion: pkg.PrettyVersion(), Type: stringOf(data.DistType), URL: stringOf(data.DistURL),
		URLs: data.DistURLs(), Reference: stringOf(data.DistReference), Shasum: stringOf(data.DistSha1Checksum),
		Options: transport.OptionsFrom(data.TransportOptions),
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
		SingleUseClone: singleUse,
	}
}

func stringOf(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// showOperation reports a package operation with its appendix, such as ": Extracting archive".
func (m *Manager) showOperation(op resolve.Operation, appendix string) {
	row := resolve.OperationRow(op, false)
	row.Note = strings.TrimPrefix(appendix, ": ")
	m.IO.Emit(ui.Event{Kind: ui.EventPackageOperation, Text: "  - " + op.Show(false) + appendix, Row: row})
}
