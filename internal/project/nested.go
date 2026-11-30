package project

import (
	"fmt"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/script"
	"github.com/WendellAdriel/pico/internal/version"
)

// PluginInstall holds the Composer\Installer settings that only an install a plugin starts changes.
type PluginInstall struct {
	WriteLock, ExecuteOperations bool
	IgnoredTypes, AllowedTypes   []string
	TemporaryConstraints         []resolve.Requirement
	AdditionalFixedRepository    repository.Repository
	// Config is the plugin's own Config, which the installer reads instead of the project's, or nil.
	Config *composerconfig.Config
	// PluginsDisabled installs plugins without activating them, after the plugin called disablePlugins().
	PluginsDisabled bool
	// RunScripts off dispatches no command, package or autoload events, which no Composer command does.
	RunScripts bool
}

// installerSettings describe this install as the Composer\Installer plugins find while it runs.
func (p *Project) installerSettings(o InstallOptions, u *UpdateOptions) script.InstallerSettings {
	s := script.InstallerSettings{
		DevMode: o.DevMode, DryRun: o.DryRun, DownloadOnly: o.DownloadOnly, Verbose: o.Verbose,
		PreferSource: o.PreferSource, PreferDist: o.PreferDist, DumpAutoloader: o.DumpAutoloader,
		OptimizeAutoloader: o.Optimize || o.Authoritative, ClassMapAuthoritative: o.Authoritative,
		ApcuAutoloader: o.Apcu, ApcuAutoloaderPrefix: o.ApcuPrefix, StrictPsrAutoloader: o.StrictPsr,
		RunScripts: true, Install: true, Audit: o.Audit, ErrorOnAudit: o.ErrorOnAudit, AuditFormat: o.AuditFormat,
		IgnorePlatformReqs: false, Policy: "config",
	}
	if p.noBlocking(o) {
		s.Policy = "noBlocking"
	} else if o.NoCooldown {
		s.Policy = "noCooldown"
	}
	switch {
	case o.PlatformFilter.IgnoresAll():
		s.IgnorePlatformReqs = true
	case o.PlatformFilter.IsList():
		s.IgnorePlatformReqs = o.PlatformFilter.Requirements()
	}
	if u != nil {
		s.Update, s.Install, s.UpdateMirrors = true, u.Install, u.UpdateMirrors
		s.UpdateAllowList, s.UpdateAllowTransitiveDependencies = u.AllowList, u.AllowTransitive
		s.PreferStable, s.PreferLowest, s.MinimalUpdate = u.PreferStable, u.PreferLowest, u.MinimalChanges
	}
	return s
}

// NestedOptions apply the settings of the install a plugin started to base, the options of the command
// that runs it. Update options are nil for an install from the lock.
func (p *Project) NestedOptions(base InstallOptions, s script.InstallerSettings) (InstallOptions, *UpdateOptions, error) {
	o := base
	o.DevMode, o.DryRun, o.DownloadOnly, o.Verbose = s.DevMode, s.DryRun, s.DownloadOnly, s.Verbose
	o.PreferSource, o.PreferDist, o.DumpAutoloader = s.PreferSource, s.PreferDist, s.DumpAutoloader
	o.Optimize, o.Authoritative, o.StrictPsr = s.OptimizeAutoloader, s.ClassMapAuthoritative, s.StrictPsrAutoloader
	o.Apcu, o.ApcuPrefix = s.ApcuAutoloader, s.ApcuAutoloaderPrefix
	o.Audit, o.ErrorOnAudit, o.AuditFormat = s.Audit, s.ErrorOnAudit, s.AuditFormat
	// The plugin's PolicyConfig, unlike the command's, ignores COMPOSER_NO_BLOCKING.
	o.NoBlocking, o.NoCooldown = s.Policy == "noBlocking", s.Policy == "noCooldown"
	switch ignore := s.IgnorePlatformReqs.(type) {
	case bool:
		o.PlatformFilter = platform.IgnoreNothing()
		if ignore {
			o.PlatformFilter = platform.IgnoreAll()
		}
	case []any:
		names := make([]string, 0, len(ignore))
		for _, name := range ignore {
			names = append(names, phpjson.ToString(name))
		}
		o.PlatformFilter = platform.IgnoreList(names)
	default:
		return base, nil, fmt.Errorf("a plugin started an install with the platform requirement filter %v, which Pico cannot run", ignore)
	}
	plugin, err := p.pluginInstall(s)
	if err != nil {
		return base, nil, err
	}
	o.Plugin = plugin
	if !s.Update {
		return o, nil, nil
	}
	return o, &UpdateOptions{
		Install: s.Install, AllowList: s.UpdateAllowList, AllowTransitive: s.UpdateAllowTransitiveDependencies,
		UpdateMirrors: s.UpdateMirrors, PreferStable: s.PreferStable, PreferLowest: s.PreferLowest, MinimalChanges: s.MinimalUpdate,
	}, nil
}

// pluginInstall reads the settings only a plugin's install sends.
func (p *Project) pluginInstall(s script.InstallerSettings) (*PluginInstall, error) {
	plugin := &PluginInstall{
		WriteLock: p.lockEnabled(), ExecuteOperations: true, RunScripts: s.RunScripts,
		IgnoredTypes: s.IgnoredTypes, AllowedTypes: s.AllowedTypes, PluginsDisabled: s.PluginsDisabled,
	}
	if s.ExecuteOperations != nil {
		plugin.ExecuteOperations = *s.ExecuteOperations
	}
	if s.WriteLock != nil {
		plugin.WriteLock = *s.WriteLock
	}
	if s.IgnoredTypes == nil {
		plugin.IgnoredTypes = []string{"php-ext", "php-ext-zend"}
	}
	if len(s.Config) > 0 {
		settings, err := phpjson.Decode(s.Config, true)
		if err != nil {
			return nil, err
		}
		// The plugin's Config usually holds what the project's does, as a Config Factory::create built.
		if values, ok := settings.(*phpjson.Array); ok && !phpjson.Equal(values, phpjson.Path(p.Config.Raw(), "config")) {
			plugin.Config = p.Config.WithSettings(values)
		}
	}
	var err error
	if plugin.TemporaryConstraints, err = temporaryConstraints(s.TemporaryConstraints); err != nil {
		return nil, err
	}
	if s.AdditionalFixedRepository != nil {
		if plugin.AdditionalFixedRepository, err = fixedRepository(s.AdditionalFixedRepository); err != nil {
			return nil, err
		}
	}
	return plugin, nil
}

// temporaryConstraints parses the constraints a plugin gave setTemporaryConstraints, keyed by the names as
// it sent them: Composer looks them up by lowercase name, so a mixed-case key matches nothing.
func temporaryConstraints(raw []byte) ([]resolve.Requirement, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	decoded, err := phpjson.Decode(raw, true)
	if err != nil {
		return nil, err
	}
	list, _ := decoded.(*phpjson.Array)
	if list == nil {
		return nil, nil
	}
	requirements := make([]resolve.Requirement, 0, list.Len())
	for i, name := range list.Keys() {
		constraint, err := version.ParseConstraints(phpjson.ToString(list.Values()[i]))
		if err != nil {
			return nil, fmt.Errorf("a plugin started an install with a temporary constraint Pico cannot read for %s: %w", name.String(), err)
		}
		requirements = append(requirements, resolve.Requirement{Name: name.String(), Constraint: constraint})
	}
	return requirements, nil
}

// fixedRepository builds the repository a plugin gave setAdditionalFixedRepository, each alias over the
// package it aliases.
func fixedRepository(fixed *script.FixedRepository) (repository.Repository, error) {
	loaded := make([]*packages.Package, len(fixed.Packages))
	for i, entry := range fixed.Packages {
		if entry.AliasOf != nil {
			continue
		}
		data, err := phpjson.Decode(entry.Dump, true)
		if err != nil {
			return nil, err
		}
		dump, _ := data.(*phpjson.Array)
		if dump == nil {
			return nil, fmt.Errorf("a plugin's fixed repository holds a package Pico cannot read")
		}
		pkg, err := packages.Loader{}.Load(dump, packages.KindComplete)
		if err != nil {
			return nil, err
		}
		if alias, ok := pkg.(*packages.Alias); ok {
			loaded[i] = alias.AliasOf()
		} else if loaded[i], ok = pkg.(*packages.Package); !ok {
			return nil, fmt.Errorf("a plugin's fixed repository holds a package Pico cannot read")
		}
	}
	var list []packages.Interface
	for i, entry := range fixed.Packages {
		switch {
		case entry.AliasOf != nil:
			of := *entry.AliasOf
			if of < 0 || of >= len(loaded) || loaded[of] == nil {
				return nil, fmt.Errorf("a plugin's fixed repository holds an alias Pico cannot read")
			}
			list = append(list, packages.NewAlias(loaded[of], entry.Version, entry.PrettyVersion))
		case !entry.Hidden:
			list = append(list, loaded[i])
		}
	}
	var repo interface {
		repository.Repository
		AddPackage(packages.Interface) error
	}
	if fixed.Installed {
		repo = repository.NewInstalledArray()
	} else {
		repo, _ = repository.NewArray()
	}
	for _, pkg := range list {
		if err := repo.AddPackage(pkg); err != nil {
			return nil, err
		}
	}
	return repo, nil
}

// HeldProjectLock is the project lock this run holds, or "".
func (p *Project) HeldProjectLock() string { return p.heldLock }

// AdoptInstall takes over the lock files and installed packages a nested install left, which Composer's
// outer install reads from disk again.
func (p *Project) AdoptInstall(nested *Project) {
	p.Lock, p.locker, p.Local = nested.Lock, nested.locker, nested.Local
}
