package repository

import (
	"regexp"

	"github.com/WendellAdriel/pico/internal/advisory"
	"github.com/WendellAdriel/pico/internal/filterlist"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/version"
)

// Filter is FilterRepository: a repository limited by its "only" or "exclude" name patterns, and
// non-canonical when "canonical" is false so lower-priority repositories still offer its names.
//
// Security advisories and filter lists pass through it, limited to the names it allows.
type Filter struct {
	repo      Repository
	only      *regexp.Regexp
	exclude   *regexp.Regexp
	canonical bool
}

// ArgumentError is InvalidArgumentException: a configuration value of the wrong shape.
type ArgumentError struct{ Message string }

func (e *ArgumentError) Error() string { return e.Message }

// NewFilter wraps repo with the only, exclude and canonical options of its configuration.
func NewFilter(repo Repository, options *phpjson.Array) (*Filter, error) {
	r := &Filter{repo: repo, canonical: true}
	patterns := func(key string) (*regexp.Regexp, error) {
		value := options.Value(key)
		if value == nil {
			return nil, nil
		}
		list, ok := value.(*phpjson.Array)
		if !ok {
			return nil, &ArgumentError{`"` + key + `" key for repository ` + repo.Name() + " should be an array"}
		}
		names := make([]string, 0, list.Len())
		for _, name := range list.Values() {
			names = append(names, phpjson.ToString(name))
		}
		return packages.NamesToRegexp(names), nil
	}
	var err error
	if r.only, err = patterns("only"); err != nil {
		return nil, err
	}
	if r.exclude, err = patterns("exclude"); err != nil {
		return nil, err
	}
	if r.only != nil && r.exclude != nil {
		return nil, &ArgumentError{`Only one of "only" and "exclude" can be specified for repository ` + repo.Name()}
	}
	if value := options.Value("canonical"); value != nil {
		canonical, ok := value.(bool)
		if !ok {
			return nil, &ArgumentError{`"canonical" key for repository ` + repo.Name() + " should be a boolean"}
		}
		r.canonical = canonical
	}
	return r, nil
}

// Name is the wrapped repository's name.
func (r *Filter) Name() string { return r.repo.Name() }

// Repository is the wrapped repository.
func (r *Filter) Repository() Repository { return r.repo }

func (r *Filter) allowed(name string) bool {
	switch {
	case r.only != nil:
		return r.only.MatchString(name)
	case r.exclude != nil:
		return !r.exclude.MatchString(name)
	}
	return true
}

// HasPackage asks the wrapped repository for an allowed package, as Composer does since 2.11.4 (700ac6f79).
func (r *Filter) HasPackage(pkg packages.Interface) (bool, error) {
	if !r.allowed(pkg.Name()) {
		return false, nil
	}
	return r.repo.HasPackage(pkg)
}

// FindPackage finds an allowed package.
func (r *Filter) FindPackage(name string, constraint version.Constraint) (packages.Interface, error) {
	if !r.allowed(name) {
		return nil, nil
	}
	return r.repo.FindPackage(name, constraint)
}

// FindPackages finds the allowed packages.
func (r *Filter) FindPackages(name string, constraint version.Constraint) ([]packages.Interface, error) {
	if !r.allowed(name) {
		return nil, nil
	}
	return r.repo.FindPackages(name, constraint)
}

// LoadPackages loads the allowed names; a non-canonical repository reports none of them as found.
func (r *Filter) LoadPackages(req LoadRequest) (LoadResult, error) {
	var names []Wanted
	for _, wanted := range req.Names {
		if r.allowed(wanted.Name) {
			names = append(names, wanted)
		}
	}
	if len(names) == 0 {
		return LoadResult{}, nil
	}
	req.Names = names
	result, err := r.repo.LoadPackages(req)
	if err != nil {
		return result, err
	}
	if !r.canonical {
		result.NamesFound = nil
	}
	return result, nil
}

// Search keeps the allowed hits.
func (r *Filter) Search(query string, mode SearchMode, packageType *string) ([]SearchResult, error) {
	results, err := r.repo.Search(query, mode, packageType)
	if err != nil {
		return nil, err
	}
	var allowed []SearchResult
	for _, result := range results {
		if r.allowed(result.Name) {
			allowed = append(allowed, result)
		}
	}
	return allowed, nil
}

// Packages lists the allowed packages.
func (r *Filter) Packages() ([]packages.Interface, error) {
	pkgs, err := r.repo.Packages()
	if err != nil {
		return nil, err
	}
	var allowed []packages.Interface
	for _, pkg := range pkgs {
		if r.allowed(pkg.Name()) {
			allowed = append(allowed, pkg)
		}
	}
	return allowed, nil
}

// Providers keeps the allowed providers.
func (r *Filter) Providers(name string) ([]Provider, error) {
	providers, err := r.repo.Providers(name)
	if err != nil {
		return nil, err
	}
	var allowed []Provider
	for _, provider := range providers {
		if r.allowed(provider.Name) {
			allowed = append(allowed, provider)
		}
	}
	return allowed, nil
}

// HasSecurityAdvisories asks the wrapped repository.
func (r *Filter) HasSecurityAdvisories() (bool, error) {
	provider, ok := r.repo.(advisory.Provider)
	if !ok {
		return false, nil
	}
	return provider.HasSecurityAdvisories()
}

// SecurityAdvisories asks the wrapped repository about the allowed names.
func (r *Filter) SecurityAdvisories(wanted *advisory.Wanted, allowPartial bool) (advisory.ByPackage, error) {
	provider, ok := r.repo.(advisory.Provider)
	if !ok {
		return nil, nil
	}
	return provider.SecurityAdvisories(wanted.Without(r.disallowed), allowPartial)
}

// HasFilter asks the wrapped repository.
func (r *Filter) HasFilter() (bool, error) {
	provider, ok := r.repo.(filterlist.Provider)
	if !ok {
		return false, nil
	}
	return provider.HasFilter()
}

// Filter asks the wrapped repository about the allowed names.
func (r *Filter) Filter(wanted *advisory.Wanted, lists []string) (filterlist.ByList, error) {
	provider, ok := r.repo.(filterlist.Provider)
	if !ok {
		return nil, nil
	}
	return provider.Filter(wanted.Without(r.disallowed), lists)
}

// FilterLists asks the wrapped repository.
func (r *Filter) FilterLists() ([]string, error) {
	provider, ok := r.repo.(filterlist.Provider)
	if !ok {
		return nil, nil
	}
	return provider.FilterLists()
}

func (r *Filter) disallowed(name string) bool { return !r.allowed(name) }
