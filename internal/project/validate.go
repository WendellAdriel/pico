package project

import (
	"os"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/install"
	"github.com/WendellAdriel/pico/internal/lock"
)

// LockErrors is what validate reports about the lock: whether it is stale, then the root requirements the
// locked packages do not satisfy. It is empty without a lock, or with the lock setting off, where
// Composer's locker reads no file.
func (p *Project) LockErrors() ([]string, error) {
	if !p.IsLocked() || !p.lockEnabled() {
		return nil, nil
	}
	locker, err := p.readLocker()
	if err != nil {
		return nil, err
	}
	var errs []string
	if fresh, err := locker.IsFresh(); err != nil {
		return nil, err
	} else if !fresh {
		errs = append(errs, "- The lock file is not up to date with the latest changes in composer.json, it is recommended that you run `composer update` or `composer update <package name>`.")
	}
	missing, err := locker.MissingRequirementInfo(p.Root, true)
	if err != nil {
		return nil, err
	}
	return append(errs, missing...), nil
}

// readLocker is a locker over composer.lock, or over the lock data rebuilt from pico.lock without the
// packages' own composer.json. Without a lock, reading it fails as Composer's does.
func (p *Project) readLocker() (*lock.Locker, error) {
	composerJSON, err := os.ReadFile(p.Paths.Composer)
	if err != nil {
		return nil, err
	}
	file := &lockFile{p: p, data: p.Lock.ComposerData}
	locker, err := lock.NewLocker(file, composerJSON)
	if err != nil {
		return nil, err
	}
	if file.data == nil && p.IsLocked() {
		if file.data, err = p.lockDataFromPicoLock(nil, locker, false, true, nil); err != nil {
			return nil, err
		}
	}
	return locker, nil
}

// Dependency is an installed package's composer.json.
type Dependency struct {
	Name, File string
}

// DependencyManifests lists the composer.json of each installed package that has one, aliases included,
// as validate --with-dependencies reads them.
func (p *Project) DependencyManifests() ([]Dependency, error) {
	installed, err := p.Local.Packages()
	if err != nil {
		return nil, err
	}
	paths := &install.Manager{VendorDir: p.VendorDir}
	var deps []Dependency
	for _, pkg := range installed {
		path, err := paths.InstallPath(pkg)
		if err != nil {
			return nil, err
		}
		if path == "" {
			continue
		}
		file := path + "/composer.json"
		if fsutil.IsDir(path) && fsutil.Exists(file) {
			deps = append(deps, Dependency{Name: pkg.PrettyName(), File: file})
		}
	}
	return deps, nil
}
