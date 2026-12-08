package repository

import (
	"strings"

	"github.com/WendellAdriel/pico/internal/advisory"
	"github.com/WendellAdriel/pico/internal/filterlist"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// InvalidError is InvalidRepositoryException: a repository whose configuration cannot be used.
type InvalidError struct{ Message string }

func (e *InvalidError) Error() string { return e.Message }

// Package is PackageRepository: packages defined inline in a "package" repository entry.
// Its security-advisories and filter keys make it an advisory and filter list provider.
type Package struct {
	Array
	definitions        []any
	securityAdvisories *phpjson.Array
	filter             *phpjson.Array
}

// NewPackage reads a "package" repository entry: one package definition or a list of them.
func NewPackage(repoConfig *phpjson.Array) *Package {
	r := &Package{}
	definitions, _ := repoConfig.Value("package").(*phpjson.Array)
	switch {
	case definitions == nil:
		r.definitions = []any{repoConfig.Value("package")}
	case definitions.Len() > 0 && definitions.Keys()[0].IsInt():
		r.definitions = definitions.Values()
	default:
		r.definitions = []any{definitions}
	}
	r.securityAdvisories, _ = repoConfig.Value("security-advisories").(*phpjson.Array)
	r.filter, _ = repoConfig.Value("filter").(*phpjson.Array)
	r.owner, r.load = r, r.initialize
	return r
}

// Name is "package repo (defining N packages)".
func (r *Package) Name() string {
	return "package " + strings.TrimPrefix(r.Array.Name(), "array ")
}

func (r *Package) initialize() error {
	loader := packages.ValidatingLoader{Loader: packages.Loader{LoadOptions: true}}
	for _, definition := range r.definitions {
		config, ok := definition.(*phpjson.Array)
		if !ok {
			return &InvalidError{Message: `A repository of type "package" contains an invalid package definition: ` + phpjson.DebugType(definition) + " given\n\nInvalid package definition:\n" + phpjson.MustEncode(definition, 0)}
		}
		pkg, _, err := loader.Load(config, packages.KindComplete)
		if err != nil {
			return &InvalidError{Message: `A repository of type "package" contains an invalid package definition: ` + err.Error() + "\n\nInvalid package definition:\n" + phpjson.MustEncode(config, 0)}
		}
		if err := r.AddPackage(pkg); err != nil {
			return err
		}
	}
	return nil
}

// ErrPearRemoved is the error for a "pear" repository, which Composer 2 removed.
var ErrPearRemoved = &ArgumentError{"The PEAR repository has been removed from Composer 2.x"}

// HasSecurityAdvisories reports whether the entry lists advisories.
func (r *Package) HasSecurityAdvisories() (bool, error) {
	return r.securityAdvisories != nil && r.securityAdvisories.Len() > 0, nil
}

// SecurityAdvisories returns the listed advisories affecting the wanted versions.
func (r *Package) SecurityAdvisories(wanted *advisory.Wanted, _ bool) (advisory.ByPackage, error) {
	var result advisory.ByPackage
	if r.securityAdvisories == nil {
		return nil, nil
	}
	for i, key := range r.securityAdvisories.Keys() {
		name := key.String()
		constraint, ok := wanted.Get(name)
		if !ok {
			continue
		}
		list, _ := r.securityAdvisories.Values()[i].(*phpjson.Array)
		if list == nil {
			continue
		}
		for _, value := range list.Values() {
			data, ok := value.(*phpjson.Array)
			if !ok {
				continue
			}
			if a := advisory.Create(name, data); a.Affected.Matches(constraint) {
				result = result.Add(name, a)
			}
		}
	}
	return result, nil
}

// HasFilter reports whether the entry lists filter entries.
func (r *Package) HasFilter() (bool, error) { return r.filter != nil && r.filter.Len() > 0, nil }

// Filter returns the listed entries naming wanted packages, whatever their versions.
func (r *Package) Filter(wanted *advisory.Wanted, _ []string) (filterlist.ByList, error) {
	var result filterlist.ByList
	if r.filter == nil {
		return nil, nil
	}
	for i, key := range r.filter.Keys() {
		entries, _ := r.filter.Values()[i].(*phpjson.Array)
		if entries == nil {
			continue
		}
		for _, value := range entries.Values() {
			data, ok := value.(*phpjson.Array)
			if !ok {
				continue
			}
			entry, err := filterlist.Create(key.String(), data)
			if err != nil {
				return nil, err
			}
			if _, ok := wanted.Get(entry.PackageName); ok {
				result = result.Add(key.String(), entry)
			}
		}
	}
	return result, nil
}

// FilterLists names the entry's lists.
func (r *Package) FilterLists() ([]string, error) {
	if r.filter == nil {
		return nil, nil
	}
	var names []string
	for _, key := range r.filter.Keys() {
		names = append(names, key.String())
	}
	return names, nil
}
