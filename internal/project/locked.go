package project

import (
	"os"
	"time"

	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
)

// IsLocked is Locker::isLocked: the project has a lock to install from.
func (p *Project) IsLocked() bool {
	return p.Lock.Source != lock.NeedsUpdate
}

// LockedPackages loads the locked packages, the dev ones too with dev. pico.lock holds every field these
// packages need, also when it was just imported from composer.lock.
func (p *Project) LockedPackages(dev bool) ([]packages.Interface, error) {
	var pkgs []packages.Interface
	for _, locked := range p.Lock.Lock.Packages {
		if locked.Dev && !dev {
			continue
		}
		data, err := locked.PackageData(nil)
		if err != nil {
			return nil, err
		}
		pkg, err := packages.Loader{LoadOptions: true}.Load(data, packages.KindComplete)
		if err != nil {
			return nil, err
		}
		pkgs = append(pkgs, pkg)
	}
	return pkgs, nil
}

// ResolvedPackages lists the packages the last update locked, the dev ones too, or the installed packages
// when it locked nothing.
func (p *Project) ResolvedPackages() ([]packages.Interface, error) {
	if p.locker != nil {
		if locked, err := p.locker.IsLocked(); err != nil {
			return nil, err
		} else if locked {
			repo, err := p.locker.LockedRepository(true)
			if err != nil {
				return nil, err
			}
			return repo.Packages()
		}
	}
	return p.Local.Packages()
}

// UpdateLockHash records composer.json's new content hash in the lock files the last update wrote, with
// extra stability flags unless nil. The lock files keep their new modification times, and a vendor
// folder that was up to date with the lock is touched so it does not look older (c33cc0e5f).
func (p *Project) UpdateLockHash(stabilityFlags *phpjson.Array) error {
	if p.locker == nil {
		return nil
	}
	if locked, err := p.locker.IsLocked(); err != nil || !locked {
		return err
	}
	contents, err := os.ReadFile(p.Paths.Composer)
	if err != nil {
		return err
	}
	// A vendor folder older than the lock still needs an install, so it keeps looking outdated.
	vendorUpToDate := false
	if vendor, err := os.Stat(p.VendorDir); err == nil && vendor.IsDir() {
		for _, path := range []string{p.Paths.ComposerLock, p.Paths.PicoLock} {
			if lockInfo, err := os.Stat(path); err == nil {
				// Whole seconds, as PHP's filemtime has.
				vendorUpToDate = vendor.ModTime().Unix() >= lockInfo.ModTime().Unix()
				break
			}
		}
	}
	var process func(*phpjson.Array)
	if stabilityFlags != nil {
		process = func(data *phpjson.Array) { lock.SetStabilityFlags(data, stabilityFlags) }
	}
	if err := p.locker.UpdateHash(contents, process); err != nil {
		return err
	}
	if vendorUpToDate {
		// Keeps make-style "vendor: composer.lock" rules from reinstalling.
		now := time.Now()
		_ = os.Chtimes(p.VendorDir, now, now)
	}
	return nil
}

// UpdatedPackages names the packages the last update's lock installs or updates, as bump-after-update
// reads them from the lock transaction.
func (p *Project) UpdatedPackages() []string { return p.updated }

// Resolved reports whether the last update resolved its requirements, so a failure came after that.
func (p *Project) Resolved() bool { return p.resolved }

// PlatformRepository is the platform after config.platform, and the running PHP's major.minor.release.
func (p *Project) PlatformRepository() (*repository.Platform, string, error) {
	overrides, err := configArray(p, "platform")
	if err != nil {
		return nil, "", err
	}
	facts, err := p.platformFacts()
	if err != nil {
		return nil, "", err
	}
	repo, err := platform.New(facts, overrides)
	if err != nil {
		return nil, "", err
	}
	platformRepo, err := repository.NewPlatform(repo)
	if err != nil {
		return nil, "", err
	}
	return platformRepo, resolve.PHPRelease(facts), nil
}

func configArray(p *Project, key string) (*phpjson.Array, error) {
	value, err := p.Config.Get(key, 0)
	if err != nil {
		return nil, err
	}
	array, _ := value.(*phpjson.Array)
	return array, nil
}
