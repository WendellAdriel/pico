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
	// Git serves source installs.
	Git *vcs.GitDownloader
	// Integrity is the lock's integrity value for each package name, checked when a dist is fetched.
	Integrity map[string]string

	// Entries are the store entries of the dists this run fetched, by package name.
	Entries map[string]*store.Entry

	path *pathDownloader
	tx   *transaction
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
	defer func() { err = errors.Join(err, m.tx.close()) }()
	for _, operation := range operations {
		if err := m.download(local, operation); err != nil {
			return err
		}
	}
	for _, operation := range operations {
		if err := m.execute(local, operation, devMode); err != nil {
			return err
		}
	}
	return m.write(local, devMode)
}

func (m *Manager) prepare() error {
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
	if m.Getenv == nil {
		m.Getenv = os.LookupEnv
	}
	if m.Workers < 1 {
		m.Workers = 1
	}
	m.path = &pathDownloader{io: m.IO, cwd: m.Cwd, getenv: m.Getenv}
	m.Entries = map[string]*store.Entry{}
	m.tx, err = openTransaction(filepath.Join(m.VendorDir, "composer"))
	return err
}

func (m *Manager) write(local resolve.LocalRepository, devMode bool) error {
	if w, ok := local.(writer); ok {
		if err := w.Write(devMode, m, m.Cwd); err != nil {
			return err
		}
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
		return m.fetch(pkg, source)
	})
}

func (m *Manager) fetch(pkg packages.Interface, source string) error {
	path, _ := m.InstallPath(pkg)
	switch kindOf(pkg) {
	case "path":
		return m.path.check(pkg, path)
	case "git":
		if m.Git == nil {
			return errors.New("git source installs are not configured")
		}
		return m.Git.Download(m.context(), sourceOf(pkg))
	case "source":
		return fmt.Errorf("Unknown downloader type: %s. Available types: git, path, zip, tar, gzip, xz, phar, rar.", stringOf(pkg.Data().SourceType))
	}
	if m.Store == nil || m.Dists == nil {
		return errors.New("dist installs are not configured")
	}
	entry, _, err := m.Dists.Fetch(m.context(), m.Store, distOf(pkg), m.Integrity[pkg.Name()])
	if err != nil {
		return err
	}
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
	var err error
	switch op := operation.(type) {
	case resolve.MarkAliasInstalledOperation:
		m.IO.WriteErrorAt(ui.Debug, "  - "+op.Show(false))
		if has, _ := local.HasPackage(op.Package); !has {
			return local.AddPackage(op.Package)
		}
		return nil
	case resolve.MarkAliasUninstalledOperation:
		m.IO.WriteErrorAt(ui.Debug, "  - "+op.Show(false))
		return local.RemovePackage(op.Package)
	case resolve.InstallOperation:
		err = m.install(local, op.Package)
	case resolve.UpdateOperation:
		err = m.update(local, op)
	case resolve.UninstallOperation:
		err = m.uninstall(local, op.Package)
	default:
		return nil
	}
	if err != nil {
		pkg, _ := targetOf(operation)
		label := strings.ToUpper(operation.Type()[:1]) + operation.Type()[1:]
		m.IO.WriteError("    <error>" + label + " of " + pkg.PrettyName() + " failed</error>")
		return err
	}
	return m.write(local, devMode)
}

func (m *Manager) install(local resolve.LocalRepository, pkg packages.Interface) error {
	if pkg.Data().PackageType() == "metapackage" {
		m.IO.WriteError("  - " + resolve.InstallOperation{Package: pkg}.Show(false))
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
		m.IO.WriteError("  - " + op.Show(false))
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
		m.IO.WriteError("  - " + resolve.UninstallOperation{Package: pkg}.Show(false))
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
		return m.staged(path, func(stage string) error { return m.Git.Install(m.context(), sourceOf(pkg), stage) })
	}
	if output {
		m.IO.WriteError("  - " + resolve.InstallOperation{Package: pkg}.Show(false) + archiveAppendix(pkg))
	}
	return m.staged(path, func(stage string) error { return m.materialize(pkg, stage) })
}

func (m *Manager) materialize(pkg packages.Interface, stage string) error {
	entry := m.Entries[pkg.Name()]
	if entry == nil {
		return fmt.Errorf("%s was not downloaded", pkg.PrettyName())
	}
	_, err := m.Store.Materialize(entry, stage, store.CloneOrCopy(), m.Workers)
	return err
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
	if initialKind != targetKind {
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
		m.IO.WriteError("  - " + op.Show(false) + appendix)
		return m.installCode(target, targetPath, false)
	}
	m.IO.WriteError("  - " + op.Show(false) + archiveAppendix(target))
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
		if err := m.Git.Prepare(m.context(), "uninstall", sourceOf(pkg), path); err != nil {
			return err
		}
	}
	if output {
		m.IO.WriteError("  - " + resolve.UninstallOperation{Package: pkg}.Show(false))
	}
	return m.tx.discard(path)
}

func addIfMissing(local resolve.LocalRepository, pkg packages.Interface) error {
	if has, _ := local.HasPackage(pkg); has {
		return nil
	}
	return local.AddPackage(pkg)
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
