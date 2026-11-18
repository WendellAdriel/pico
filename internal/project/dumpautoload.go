package project

import (
	"github.com/WendellAdriel/pico/internal/autoload"
	"github.com/WendellAdriel/pico/internal/classmap"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/install"
	"github.com/WendellAdriel/pico/internal/repository"
)

// DumpOptions are dump-autoload's switches on top of the shared autoloader options.
type DumpOptions struct {
	InstallOptions
	// DevMode is --dev or --no-dev; nil follows the last install, as recorded in installed.json.
	DevMode         *bool
	StrictAmbiguous bool
}

// RejectUnsupportedDump stops dump-autoload before any output when it would need autoload scripts or
// an installed plugin, which Pico cannot run yet.
func (p *Project) RejectUnsupportedDump(o InstallOptions) error {
	if err := p.rejectUnsupported(o, "dump-autoload"); err != nil {
		return err
	}
	if o.NoPlugins {
		return nil
	}
	installed, err := p.Local.Packages()
	if err != nil {
		return err
	}
	return p.rejectPluginPackages(installed)
}

// MissingInstalls reports whether an installed package's folder is gone from vendor/.
func (p *Project) MissingInstalls() (bool, error) {
	installed, err := repository.CanonicalPackages(p.Local)
	if err != nil {
		return false, err
	}
	paths := &install.Manager{VendorDir: p.VendorDir}
	for _, pkg := range installed {
		path, err := paths.InstallPath(pkg)
		if err != nil {
			return false, err
		}
		if path != "" && !fsutil.Exists(path) {
			return true, nil
		}
	}
	return false, nil
}

// DumpAutoload writes vendor/composer's autoloader for the installed packages, as AutoloadGenerator::dump
// does for dump-autoload, and returns the class map. A dry run writes nothing.
func (p *Project) DumpAutoload(o DumpOptions) (*classmap.ClassMap, error) {
	installers, err := p.CreateInstallers()
	if err != nil {
		return nil, err
	}
	unlockStore, err := installers.Store.Shared(p.Ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = unlockStore() }()
	if !o.DryRun {
		unlock, err := install.LockProject(p.Ctx, p.VendorDir)
		if err != nil {
			return nil, err
		}
		defer func() { _ = unlock() }()
	}

	lockHash := ""
	if p.IsLocked() {
		lockHash = p.Lock.Lock.ContentHash
	}
	opts := p.autoloadOptions(o.InstallOptions, o.DevMode, lockHash)
	opts.DryRun, opts.StrictAmbiguous = o.DryRun, o.StrictAmbiguous
	opts.Cache = p.autoloadCache(installers.Store)
	return autoload.Dump(p.IO, p.Local, p.Root, installers.Manager, opts)
}
