package project

import (
	"errors"
	"os"

	"github.com/WendellAdriel/pico/internal/cache"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/repository"
)

// ErrShowNeedsLock is show --locked's error for a project without a lock.
var ErrShowNeedsLock = errors.New("A valid composer.json and composer.lock files is required to run this command with --locked")

// ShowInstalled is the repository show lists by default: the installed packages, the root package too
// with self, and without noDev only the packages the root's require needs.
func (p *Project) ShowInstalled(self, noDev bool) (*repository.Installed, error) {
	var root repository.Repository = repository.NewInstalledArray()
	if self {
		var err error
		if root, err = repository.NewRootPackage(packages.Clone(p.Root)); err != nil {
			return nil, err
		}
	}
	if !noDev {
		return repository.NewInstalled(root, p.Local)
	}
	installed, err := p.Local.Packages()
	if err != nil {
		return nil, err
	}
	required := repository.NewInstalledArray()
	for _, pkg := range repository.FilterRequiredPackages(installed, p.Root, false) {
		if err := required.AddPackage(packages.Clone(pkg)); err != nil {
			return nil, err
		}
	}
	return repository.NewInstalled(root, required)
}

// ShowLocked is the repository show --locked lists: the locked packages, the dev ones unless noDev, and
// the root package with self.
func (p *Project) ShowLocked(self, noDev bool) (*repository.Installed, error) {
	if !p.IsLocked() {
		return nil, ErrShowNeedsLock
	}
	locked, err := p.LockedRepository(!noDev)
	if err != nil {
		return nil, err
	}
	if self {
		if err := locked.AddPackage(packages.Clone(p.Root)); err != nil {
			return nil, err
		}
	}
	return repository.NewInstalled(locked)
}

// LockedRepository is Locker::getLockedRepository: the locked packages, the dev ones with withDev.
func (p *Project) LockedRepository(withDev bool) (*repository.Lock, error) {
	locker, err := p.readLocker()
	if err != nil {
		return nil, err
	}
	return locker.LockedRepository(withDev)
}

// RootRequires is ShowCommand::getRootRequires: the names the root package requires, dev ones included.
func (p *Project) RootRequires() []string {
	var names []string
	for _, linkType := range []string{packages.Require, packages.DevRequire} {
		for _, link := range p.Root.Links(linkType) {
			names = append(names, link.Target)
		}
	}
	return names
}

// InstallPath is InstallationManager::getInstallPath, or false for a metapackage, which has none.
func (p *Project) InstallPath(pkg packages.Interface) (string, bool) {
	path, _ := p.installPaths().InstallPath(pkg)
	if path != "" {
		// LibraryInstaller::getInstallPath creates the vendor folder first.
		_ = os.MkdirAll(p.VendorDir, 0o777) // #nosec G301 -- Filesystem::ensureDirectoryExists; the umask applies.
	}
	return path, path != ""
}

// RepoCacheUsable is Cache::isUsable for cache-repo-dir: whether repository metadata can be cached.
func (p *Project) RepoCacheUsable() bool {
	dir, err := p.setting("cache-repo-dir")
	return err == nil && cache.IsUsable(dir)
}

// LockedPlatformRepository is the platform with the lock's platform-overrides, which commands reading the
// lock instead of vendor/ check against.
func (p *Project) LockedPlatformRepository() (*repository.Platform, error) {
	locker, err := p.readLocker()
	if err != nil {
		return nil, err
	}
	overrides, err := locker.PlatformOverrides()
	if err != nil {
		return nil, err
	}
	facts, err := p.platformFacts()
	if err != nil {
		return nil, err
	}
	real, err := platform.New(facts, overrides)
	if err != nil {
		return nil, err
	}
	return repository.NewPlatform(real)
}
