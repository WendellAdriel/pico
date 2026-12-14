package project

import (
	"errors"
	"slices"

	"github.com/WendellAdriel/pico/internal/autoload"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/ui"
)

// ErrNothingToReinstall is returned when no installed package matches, after Composer's warning.
var ErrNothingToReinstall = errors.New("nothing to reinstall")

// ReinstallOptions are the reinstall command's switches.
type ReinstallOptions struct {
	InstallOptions
	// Packages are name patterns, and Types exact package types; only one of them may be set.
	Packages, Types []string
}

// Reinstall is ReinstallCommand::execute: it uninstalls the selected installed packages, installs them
// again in dependency order, and dumps the autoloader unless o.DumpAutoloader is off.
func (p *Project) Reinstall(o ReinstallOptions) error {
	selected, err := p.reinstallSelection(o)
	if err != nil {
		return err
	}
	uninstalls, installs, err := p.reinstallOperations(selected)
	if err != nil {
		return err
	}

	installers, err := p.CreateInstallers()
	if err != nil {
		return err
	}
	unlockStore, err := installers.Store.Shared(p.Ctx)
	if err != nil {
		return err
	}
	defer func() { _ = unlockStore() }()
	unlock, err := p.lockProject()
	if err != nil {
		return err
	}
	defer func() { _ = unlock() }()

	m := installers.Manager
	m.Integrity = p.lockIntegrity()
	if o.PreferSource {
		m.PreferredInstall = "source"
	} else if o.PreferDist {
		m.PreferredInstall = "dist"
	}
	devMode := p.Local.DevMode == nil || *p.Local.DevMode
	installed, err := p.Local.Packages()
	if err != nil {
		return err
	}
	m.KeepPatches = o.NoPlugins
	if !o.NoPlugins {
		if err := p.preparePatches(m, installed, false); err != nil {
			return err
		}
	}
	events, err := p.events()
	if err != nil {
		return err
	}
	m.Events = events
	if !o.NoPlugins {
		m.Plugins = p.pluginInstallerFor(false)
	}
	if err := events.Script("pre-install-cmd", devMode); err != nil {
		return err
	}
	// A package whose install fails, as when a patch does not apply, stays installed as it was.
	m.Hold = true
	if err := m.Execute(p.Local, uninstalls, devMode); err != nil {
		return errors.Join(err, m.Restore(p.Local, devMode))
	}
	if err := m.Execute(p.Local, installs, devMode); err != nil {
		return errors.Join(err, m.Restore(p.Local, devMode))
	}
	if err := m.Release(); err != nil {
		return err
	}
	if fsutil.Exists(p.Paths.PicoLock) {
		if err := p.writeIndex(m.Entries); err != nil {
			return err
		}
	}
	if o.DumpAutoloader {
		lockHash := ""
		if p.IsLocked() {
			lockHash = p.Lock.Lock.ContentHash
		}
		// ReinstallCommand's generator runs the autoload scripts since 2.11.4 (8821501fa).
		opts := p.autoloadOptions(o.InstallOptions, nil, lockHash)
		opts.Cache = p.autoloadCache(installers.Store)
		opts.Scripts = events.autoloadScripts
		if _, err := autoload.Dump(p.IO, p.Local, p.Root, m, opts); err != nil {
			return err
		}
	}
	return events.Script("post-install-cmd", devMode)
}

// reinstallSelection picks the installed packages by type or by name pattern, with Composer's warnings.
func (p *Project) reinstallSelection(o ReinstallOptions) ([]packages.Interface, error) {
	installed, err := repository.CanonicalPackages(p.Local)
	if err != nil {
		return nil, err
	}
	var selected []packages.Interface
	if len(o.Types) > 0 {
		if len(o.Packages) > 0 {
			return nil, errors.New("You cannot specify package names and filter by type at the same time.")
		}
		for _, pkg := range installed {
			if slices.Contains(o.Types, pkg.Data().PackageType()) {
				selected = append(selected, pkg)
			}
		}
	} else {
		if len(o.Packages) == 0 {
			return nil, errors.New("You must pass one or more package names to be reinstalled.")
		}
		for _, pattern := range o.Packages {
			regexp := packages.NameToRegexp(pattern)
			matched := false
			for _, pkg := range installed {
				if regexp.MatchString(pkg.Name()) {
					matched = true
					selected = append(selected, pkg)
				}
			}
			if !matched {
				p.IO.Notify(ui.Normal, ui.Warning(`<warning>Pattern "`+pattern+`" does not match any currently installed packages.</warning>`,
					ui.Escape(pattern+" matches nothing"), "No installed package has a matching name.").WithTry("pico show"))
			}
		}
	}
	if len(selected) == 0 {
		p.IO.Notify(ui.Normal, ui.Warning("<warning>Found no packages to reinstall, aborting.</warning>", "Nothing to reinstall", "No installed package matched.").WithTry("pico show"))
		return nil, ErrNothingToReinstall
	}
	return selected, nil
}

// reinstallOperations removes the selected packages last-installed first, then installs them in the
// order a transaction from the other installed packages gives.
func (p *Project) reinstallOperations(selected []packages.Interface) (uninstalls, installs []resolve.Operation, err error) {
	names := map[string]bool{}
	for _, pkg := range selected {
		names[pkg.Name()] = true
	}
	all, err := p.Local.Packages()
	if err != nil {
		return nil, nil, err
	}
	var kept []packages.Interface
	for _, pkg := range all {
		if !names[pkg.Name()] {
			kept = append(kept, pkg)
		}
	}
	transaction, err := resolve.NewTransaction(kept, all)
	if err != nil {
		return nil, nil, err
	}
	installs = transaction.Operations()

	order := map[string]int{}
	for i, operation := range installs {
		if install, ok := operation.(resolve.InstallOperation); ok {
			if _, alias := install.Package.(*packages.Alias); !alias {
				order[install.Package.Name()] = i
			}
		}
	}
	slices.SortStableFunc(selected, func(a, b packages.Interface) int { return order[b.Name()] - order[a.Name()] })
	for _, pkg := range selected {
		uninstalls = append(uninstalls, resolve.UninstallOperation{Package: pkg})
	}
	return uninstalls, installs, nil
}
