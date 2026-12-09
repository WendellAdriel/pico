package resolve

import (
	"os"
	"slices"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	policyconfig "github.com/WendellAdriel/pico/internal/policy"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

func (i *Installer) problemContext(set *RepositorySet, request *Request, pool *Pool) ProblemContext {
	return ProblemContext{RepositorySet: set, Request: request, Pool: pool, Verbose: i.isVerbose(), Environment: i.Environment}
}

func (i *Installer) createPlatformRepo(forUpdate bool) (*repository.Platform, error) {
	overrides := i.Config.Platform
	if !forUpdate {
		var err error
		if overrides, err = i.Locker.PlatformOverrides(); err != nil {
			return nil, err
		}
	}
	repo, err := platform.New(i.PlatformFacts, overrides)
	if err != nil {
		return nil, err
	}
	return repository.NewPlatform(repo)
}

func (i *Installer) createRepositorySet(forUpdate bool, platformRepo *repository.Platform, rootAliases []packages.RootAlias, lockedRepo *repository.Lock) (*RepositorySet, error) {
	root := i.Root.Data()
	var minimumStability string
	var flags *phpjson.Array
	var requires []Requirement
	if forUpdate {
		minimumStability, flags = root.MinimumStability, phpjson.OrEmpty(root.StabilityFlags).Clone()
		for _, link := range mergeLinks(i.Root.Links(packages.Require), i.Root.Links(packages.DevRequire)) {
			requires = append(requires, Requirement{link.Target, link.Constraint})
		}
	} else {
		var err error
		if minimumStability, err = i.Locker.MinimumStability(); err != nil {
			return nil, err
		}
		if flags, err = i.Locker.StabilityFlags(); err != nil {
			return nil, err
		}
		flags = flags.Clone()
		lockedPackages, err := lockedRepo.Packages()
		if err != nil {
			return nil, err
		}
		for _, pkg := range lockedPackages {
			constraint := version.NewSingle(version.OpEQ, pkg.Version())
			constraint.SetPrettyString(pkg.PrettyVersion())
			requires = setRequirement(requires, Requirement{pkg.Name(), constraint})
		}
	}
	var rootRequires []Requirement
	for _, req := range requires {
		if i.PlatformFilter.IsIgnored(req.Name) {
			continue
		}
		if i.PlatformFilter.IsList() {
			req.Constraint = i.PlatformFilter.FilterConstraint(req.Name, req.Constraint, true)
		}
		rootRequires = append(rootRequires, req)
	}

	fixed := packages.Clone(i.Root)
	setRootLinks(fixed, packages.Require, nil)
	setRootLinks(fixed, packages.DevRequire, nil)
	i.fixedRootPackage = fixed
	flags.SetString(i.Root.Name(), int64(packages.Stabilities[version.ParseStability(i.Root.Version())]))

	references := map[string]string{}
	if root.References != nil {
		for _, key := range root.References.Keys() {
			value, _ := root.References.Get(key)
			references[key.String()] = phpjson.ToString(value)
		}
	}
	set := NewRepositorySet(minimumStability, flags, rootAliases, references, rootRequires, i.TemporaryConstraints)
	rootRepo, err := repository.NewRootPackage(fixed)
	if err != nil {
		return nil, err
	}
	if err := set.AddRepository(rootRepo); err != nil {
		return nil, err
	}
	if err := set.AddRepository(platformRepo); err != nil {
		return nil, err
	}
	if i.AdditionalFixedRepository != nil {
		if isInstalledRepository(i.AdditionalFixedRepository) {
			set.AllowInstalledRepositories()
		}
		if err := set.AddRepository(i.AdditionalFixedRepository); err != nil {
			return nil, err
		}
	}
	return set, nil
}

// isInstalledRepository reports an installed repository, looking one level into a composite as Composer does.
func isInstalledRepository(repo repository.Repository) bool {
	repos := []repository.Repository{repo}
	if composite, ok := repo.(*repository.Composite); ok {
		repos = composite.Repositories()
	}
	return slices.ContainsFunc(repos, func(repo repository.Repository) bool {
		switch repo.(type) {
		case *repository.Installed, *repository.InstalledArray, *repository.InstalledFilesystem:
			return true
		}
		return false
	})
}

// setRequirement is $requires[$name] = $constraint: a requirement replaces the one to the same name in place.
func setRequirement(requires []Requirement, req Requirement) []Requirement {
	for i, existing := range requires {
		if existing.Name == req.Name {
			requires[i] = req
			return requires
		}
	}
	return append(requires, req)
}

// setRootLinks is setRequires and setDevRequires: a root alias passes the links on to its root package.
func setRootLinks(pkg packages.Interface, linkType string, links packages.Links) {
	switch p := pkg.(type) {
	case *packages.Package:
		p.SetLinks(linkType, links)
	case *packages.Alias:
		p.SetLinks(linkType, links)
	}
}

func (i *Installer) createPolicy(forUpdate bool, request *Request) (*DefaultPolicy, error) {
	var preferStable, preferLowest *bool
	if !forUpdate {
		var err error
		if preferStable, err = i.Locker.PreferStable(); err != nil {
			return nil, err
		}
		if preferLowest, err = i.Locker.PreferLowest(); err != nil {
			return nil, err
		}
	}
	stable := i.PreferStable || i.Root.Data().PreferStable
	if preferStable != nil {
		stable = *preferStable
	}
	lowest := i.PreferLowest
	if preferLowest != nil {
		lowest = *preferLowest
	}
	var preferred map[string]string
	if forUpdate && i.MinimalUpdate && request != nil && request.LockedRepository() != nil {
		preferred = map[string]string{}
		lockedPackages, err := request.LockedRepository().Packages()
		if err != nil {
			return nil, err
		}
		for _, pkg := range lockedPackages {
			if _, isAlias := pkg.(*packages.Alias); isAlias || request.IsInUpdateAllowList(pkg.Name()) {
				continue
			}
			preferred[pkg.Name()] = pkg.Version()
		}
	}
	return NewDefaultPolicy(stable, lowest, preferred), nil
}

// createRequest fixes the root package and the platform packages, except the platform packages the
// root provides in a matching version.
func (i *Installer) createRequest(platformRepo *repository.Platform, lockedRepo *repository.Lock) (*Request, error) {
	request := NewRequest(lockedRepo)
	request.FixPackage(i.fixedRootPackage)
	if alias, ok := i.fixedRootPackage.(*packages.Alias); ok {
		request.FixPackage(alias.AliasOf())
	}
	fixed, err := platformRepo.Packages()
	if err != nil {
		return nil, err
	}
	if i.AdditionalFixedRepository != nil {
		additional, err := i.AdditionalFixedRepository.Packages()
		if err != nil {
			return nil, err
		}
		fixed = concat(fixed, additional)
	}
	provides := i.fixedRootPackage.Links(packages.Provide)
	for _, pkg := range fixed {
		provided, ok := provides.Get(pkg.Name())
		if pkg.Repository() != packages.Repository(platformRepo) || !ok || !provided.Constraint.Matches(version.NewSingle(version.OpEQ, pkg.Version())) {
			request.FixPackage(pkg)
		}
	}
	return request, nil
}

func (i *Installer) requirePackagesForUpdate(request *Request, lockedRepo *repository.Lock, includeDevRequires bool) error {
	if !i.UpdateMirrors {
		links := i.Root.Links(packages.Require)
		if includeDevRequires {
			links = mergeLinks(links, i.Root.Links(packages.DevRequire))
		}
		for _, link := range links {
			if err := request.RequireName(link.Target, link.Constraint); err != nil {
				return err
			}
		}
		return nil
	}
	var excluded []string
	if !includeDevRequires {
		var err error
		if excluded, err = i.Locker.DevPackageNames(); err != nil {
			return err
		}
	}
	lockedPackages, err := lockedRepo.Packages()
	if err != nil {
		return err
	}
	for _, pkg := range lockedPackages {
		if _, isAlias := pkg.(*packages.Alias); isAlias || slices.Contains(excluded, pkg.Name()) {
			continue
		}
		if err := request.RequireName(pkg.Name(), version.NewSingle(version.OpEQ, pkg.Version())); err != nil {
			return err
		}
	}
	return nil
}

func (i *Installer) createAdvisoryPoolFilter() *AdvisoryPoolFilter {
	config := i.Config.Policy
	if !config.Enabled || !config.Advisories.ShouldBlock(policyconfig.ScopeUpdate) || i.UpdateMirrors {
		return nil
	}
	return &AdvisoryPoolFilter{Config: config, IO: i.IO}
}

func (i *Installer) createFilterListPoolFilter(scope string) *FilterListPoolFilter {
	config := i.Config.Policy
	if !config.Enabled {
		return nil
	}
	hasUpdateLists := len(config.ActiveBlockFilterLists(policyconfig.ScopeUpdate)) > 0
	hasInstallLists := len(config.ActiveBlockFilterLists(policyconfig.ScopeInstall)) > 0
	// An update installs the locked packages it keeps, so the install scope lists need the filter too.
	if scope == policyconfig.ScopeInstall && !hasInstallLists || scope == policyconfig.ScopeUpdate && !hasUpdateLists && !hasInstallLists {
		return nil
	}
	return &FilterListPoolFilter{Config: config, BlockScope: scope, Repositories: i.Repositories, Downloader: i.PolicyDownloader, Context: i.PolicyContext, IO: i.IO}
}

func (i *Installer) createCooldownPoolFilter() *CooldownPoolFilter {
	config := i.Config.Policy
	if !config.Enabled || !config.Cooldown.ShouldBlock(policyconfig.ScopeUpdate) || i.UpdateMirrors {
		return nil
	}
	return &CooldownPoolFilter{Config: config.Cooldown}
}

func (i *Installer) createPoolOptimizer(policy Policy) *PoolOptimizer {
	if os.Getenv("COMPOSER_POOL_OPTIMIZER") == "0" {
		write(i.IO, ui.Debug, "Pool Optimizer was disabled for debugging purposes.")
		return nil
	}
	return NewPoolOptimizer(policy)
}

// mockLocalRepository is mockLocalRepositories: a dry run works on a copy of the installed packages.
func (i *Installer) mockLocalRepository() error {
	pkgs, err := i.Local.Packages()
	if err != nil {
		return err
	}
	var keys []string
	copies := map[string]packages.Interface{}
	for _, pkg := range pkgs {
		key := packageString(pkg)
		if _, seen := copies[key]; !seen {
			keys = append(keys, key)
		}
		copies[key] = packages.Clone(pkg)
	}
	mock := repository.NewInstalledArray()
	for _, key := range keys {
		pkg := copies[key]
		if alias, ok := pkg.(*packages.Alias); ok {
			if of, ok := copies[packageString(alias.AliasOf())].(*packages.Package); ok {
				pkg = packages.NewAlias(of, alias.Version(), alias.PrettyVersion())
				pkg.(*packages.Alias).RootPackageAlias = alias.RootPackageAlias
			}
		}
		if err := mock.AddPackage(pkg); err != nil {
			return err
		}
	}
	i.Local = mock
	return nil
}

// packageString is (string) $package: the unique name, and for an alias what it aliases.
func packageString(pkg packages.Interface) string {
	if alias, ok := pkg.(*packages.Alias); ok {
		return alias.String()
	}
	return packages.UniqueName(pkg)
}
