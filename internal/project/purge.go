package project

import (
	"slices"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/install"
	"github.com/WendellAdriel/pico/internal/packages"
)

// PurgePackages is Factory::purgePackages, which runs once plugins are loaded: it forgets each installed
// package whose files are gone, so install puts it back and show and the autoloader leave it out. It runs
// when the installed packages are first read. A replayed no-op install never reads them, and its record
// stamps every package folder, so it only replays when none is gone.
func (p *Project) PurgePackages() error {
	return p.Local.AfterLoad(p.purge)
}

func (p *Project) purge() error {
	pkgs, err := p.Local.Packages()
	if err != nil {
		return err
	}
	paths := p.installPaths()
	for _, pkg := range slices.Clone(pkgs) {
		installed, err := p.packageInstalled(paths, pkg)
		if err != nil {
			return err
		}
		if !installed {
			if err := p.Local.RemovePackage(pkg); err != nil {
				return err
			}
		}
	}
	return nil
}

// packageInstalled is InstallationManager::isPackageInstalled: the repository holds pkg and, unless it is
// a metapackage, its install path is readable. An alias needs the package it points at too.
func (p *Project) packageInstalled(paths *install.Manager, pkg packages.Interface) (bool, error) {
	has, err := p.Local.HasPackage(pkg)
	if err != nil || !has {
		return false, err
	}
	if alias, ok := pkg.(*packages.Alias); ok {
		return p.packageInstalled(paths, alias.AliasOf())
	}
	if pkg.Data().PackageType() == "metapackage" {
		return true, nil
	}
	path, err := paths.InstallPath(pkg)
	if err != nil {
		return false, err
	}
	return fsutil.IsReadable(path), nil
}
