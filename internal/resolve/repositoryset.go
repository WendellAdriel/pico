package resolve

import (
	"errors"
	"slices"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/version"
)

// FindPackages flags, as RepositorySet::ALLOW_*.
const (
	// AllowUnacceptableStabilities ignores minimum-stability and stability flags.
	AllowUnacceptableStabilities = 1
	// AllowShadowedRepositories also searches repositories after the first one that has the name.
	AllowShadowedRepositories = 2
)

// ErrPoolCreated is returned when a repository is added after the pool was built.
var ErrPoolCreated = errors.New("Pool has already been created from this repository set, it cannot be modified anymore.")

type rootAlias struct{ alias, aliasNormalized string }

// RepositorySet is the repositories a pool is built from, with the root package's stability rules,
// aliases and references.
type RepositorySet struct {
	rootAliases          map[string]map[string]rootAlias
	rootReferences       map[string]string
	repositories         []repository.Repository
	acceptable           map[string]bool
	stabilityFlags       *phpjson.Array
	rootRequires         orderedMap[version.Constraint]
	temporaryConstraints orderedMap[version.Constraint]
	locked               bool
	allowInstalled       bool
}

// NewRepositorySet configures a set. flags maps package names to stability priorities. Platform
// packages are dropped from rootRequires.
func NewRepositorySet(minimumStability string, flags *phpjson.Array, rootAliases []packages.RootAlias, rootReferences map[string]string, rootRequires, temporaryConstraints []Requirement) *RepositorySet {
	s := &RepositorySet{
		rootAliases:    map[string]map[string]rootAlias{},
		rootReferences: rootReferences,
		acceptable:     map[string]bool{},
		stabilityFlags: flags,
	}
	if s.stabilityFlags == nil {
		s.stabilityFlags = phpjson.NewObject()
	}
	for _, alias := range rootAliases {
		if s.rootAliases[alias.Package] == nil {
			s.rootAliases[alias.Package] = map[string]rootAlias{}
		}
		s.rootAliases[alias.Package][alias.Version] = rootAlias{alias.Alias, alias.AliasNormalized}
	}
	for _, stability := range packages.StabilityNames {
		if packages.Stabilities[stability] <= packages.Stabilities[minimumStability] {
			s.acceptable[stability] = true
		}
	}
	for _, require := range rootRequires {
		if !packages.IsPlatformPackage(require.Name) {
			s.rootRequires.set(require.Name, require.Constraint)
		}
	}
	for _, constraint := range temporaryConstraints {
		s.temporaryConstraints.set(constraint.Name, constraint.Constraint)
	}
	return s
}

// AllowInstalledRepositories lets installed repositories feed the pool.
func (s *RepositorySet) AllowInstalledRepositories() { s.allowInstalled = true }

// RootRequire returns the root's requirement of a name, if any.
func (s *RepositorySet) RootRequire(name string) (version.Constraint, bool) {
	return s.rootRequires.get(name)
}

// TemporaryConstraint returns the update's temporary constraint for a name, if any.
func (s *RepositorySet) TemporaryConstraint(name string) (version.Constraint, bool) {
	return s.temporaryConstraints.get(name)
}

// AddRepository adds a repository, or each repository of a composite one.
func (s *RepositorySet) AddRepository(repo repository.Repository) error {
	if s.locked {
		return ErrPoolCreated
	}
	// InstalledRepository is a CompositeRepository too, so it is unfolded the same way.
	switch composite := repo.(type) {
	case *repository.Composite:
		s.repositories = append(s.repositories, composite.Repositories()...)
		return nil
	case *repository.Installed:
		s.repositories = append(s.repositories, composite.Repositories()...)
		return nil
	}
	s.repositories = append(s.repositories, repo)
	return nil
}

// Repositories lists the repositories in priority order.
func (s *RepositorySet) Repositories() []repository.Repository { return s.repositories }

// FindPackages finds the versions of a name the constraint accepts. Without AllowShadowedRepositories
// only the first repository that knows the name is used.
func (s *RepositorySet) FindPackages(name string, constraint version.Constraint, flags int) ([]packages.Interface, error) {
	ignoreStability := flags&AllowUnacceptableStabilities != 0
	var candidates []packages.Interface
	if flags&AllowShadowedRepositories != 0 {
		for _, repo := range s.repositories {
			found, err := repo.FindPackages(name, constraint)
			if err != nil {
				return nil, err
			}
			candidates = append(candidates, found...)
		}
		if ignoreStability {
			return candidates, nil
		}
		var result []packages.Interface
		for _, candidate := range candidates {
			if s.IsPackageAcceptable(candidate.Names(true), candidate.Stability()) {
				result = append(result, candidate)
			}
		}
		return result, nil
	}
	acceptable, stabilityFlags := s.acceptable, s.stabilityFlags
	if ignoreStability {
		acceptable, stabilityFlags = allStabilities(), phpjson.NewArray()
	}
	for _, repo := range s.repositories {
		result, err := repo.LoadPackages(repository.LoadRequest{
			Names:      []repository.Wanted{{Name: name, Constraint: constraint}},
			Acceptable: acceptable,
			Flags:      stabilityFlags,
		})
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, result.Packages...)
		if containsString(result.NamesFound, name) {
			break
		}
	}
	return candidates, nil
}

// PreloadPackages is preloadPackages: one request per repository fills the cache for later FindPackages
// calls, and a repository is not asked for names an earlier one found.
func (s *RepositorySet) PreloadPackages(names []string) error {
	wanted := make([]repository.Wanted, len(names))
	for i, name := range names {
		wanted[i] = repository.Wanted{Name: name}
	}
	for _, repo := range s.repositories {
		if len(wanted) == 0 {
			return nil
		}
		result, err := repo.LoadPackages(repository.LoadRequest{Names: wanted, Acceptable: s.acceptable, Flags: s.stabilityFlags})
		if err != nil {
			return err
		}
		wanted = slices.DeleteFunc(wanted, func(w repository.Wanted) bool { return slices.Contains(result.NamesFound, w.Name) })
	}
	return nil
}

func allStabilities() map[string]bool {
	all := map[string]bool{}
	for _, stability := range packages.StabilityNames {
		all[stability] = true
	}
	return all
}

func containsString(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

// Providers lists the packages that provide a name once per package name, a later repository replacing an earlier one.
func (s *RepositorySet) Providers(name string) ([]repository.Provider, error) {
	return repository.NewComposite(s.repositories...).Providers(name)
}

// IsPackageAcceptable applies minimum-stability and the stability flags.
func (s *RepositorySet) IsPackageAcceptable(names []string, stability string) bool {
	return packages.IsPackageAcceptable(s.acceptable, s.stabilityFlags, names, stability)
}

func (s *RepositorySet) checkInstalledRepositories() error {
	for _, repo := range s.repositories {
		switch repo.(type) {
		case *repository.InstalledArray, *repository.InstalledFilesystem, *repository.Installed:
			if !s.allowInstalled {
				return errors.New("The pool can not accept packages from an installed repository")
			}
		}
	}
	return nil
}

// CreatePool builds the pool for a request. After this the set cannot change.
func (s *RepositorySet) CreatePool(request *Request, options PoolOptions) (*Pool, error) {
	if err := s.checkInstalledRepositories(); err != nil {
		return nil, err
	}
	s.locked = true
	builder := newPoolBuilder(s, options)
	return builder.buildPool(s.repositories, request)
}

// CreatePoolWithAllPackages puts every package of every repository in the pool, with root aliases.
func (s *RepositorySet) CreatePoolWithAllPackages() (*Pool, error) {
	if err := s.checkInstalledRepositories(); err != nil {
		return nil, err
	}
	s.locked = true
	var pkgs []packages.Interface
	for _, repo := range s.repositories {
		repoPackages, err := repo.Packages()
		if err != nil {
			return nil, err
		}
		for _, pkg := range repoPackages {
			pkgs = append(pkgs, pkg)
			if alias, ok := s.rootAliases[pkg.Name()][pkg.Version()]; ok {
				rootAlias := packages.NewAlias(pkg.Data(), alias.aliasNormalized, alias.alias)
				rootAlias.RootPackageAlias = true
				pkgs = append(pkgs, rootAlias)
			}
		}
	}
	return NewPool(pkgs, nil), nil
}

// CreatePoolForPackages builds a pool for the named packages alone.
func (s *RepositorySet) CreatePoolForPackages(names []string, lockedRepo *repository.Lock) (*Pool, error) {
	request := NewRequest(lockedRepo)
	var allowed []string
	for _, name := range names {
		if packages.IsPlatformPackage(name) {
			return nil, errors.New("createPoolForPackage(s) can not be used for platform packages, as they are never loaded by the PoolBuilder which expects them to be fixed. Use createPoolWithAllPackages or pass in a proper request with the platform packages you need fixed in it.")
		}
		if err := request.RequireName(name, nil); err != nil {
			return nil, err
		}
		allowed = append(allowed, phpjson.Lower(name))
	}
	if len(allowed) > 0 {
		request.RestrictPackages(allowed)
	}
	return s.CreatePool(request, PoolOptions{})
}
