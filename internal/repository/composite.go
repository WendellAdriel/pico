package repository

import (
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/version"
)

// Composite is CompositeRepository: several repositories queried in order as one.
type Composite struct {
	repos []Repository
}

// NewComposite combines repos; nested composites are flattened.
func NewComposite(repos ...Repository) *Composite {
	r := &Composite{}
	for _, repo := range repos {
		r.AddRepository(repo)
	}
	return r
}

// AddRepository appends a repository, or the repositories of a composite one.
func (r *Composite) AddRepository(repo Repository) {
	if composite, ok := repo.(interface{ Repositories() []Repository }); ok {
		for _, inner := range composite.Repositories() {
			r.AddRepository(inner)
		}
		return
	}
	r.repos = append(r.repos, repo)
}

// Repositories lists the combined repositories.
func (r *Composite) Repositories() []Repository { return r.repos }

// Name is "composite repo (<names>)".
func (r *Composite) Name() string { return "composite repo (" + joinNames(r.repos) + ")" }

func joinNames(repos []Repository) string {
	names := make([]string, len(repos))
	for i, repo := range repos {
		names[i] = repo.Name()
	}
	return strings.Join(names, ", ")
}

// HasPackage reports whether any repository holds pkg.
func (r *Composite) HasPackage(pkg packages.Interface) (bool, error) {
	for _, repo := range r.repos {
		if found, err := repo.HasPackage(pkg); err != nil || found {
			return found, err
		}
	}
	return false, nil
}

// FindPackage returns the first repository's match.
func (r *Composite) FindPackage(name string, constraint version.Constraint) (packages.Interface, error) {
	for _, repo := range r.repos {
		if pkg, err := repo.FindPackage(name, constraint); err != nil || pkg != nil {
			return pkg, err
		}
	}
	return nil, nil
}

// FindPackages concatenates every repository's matches.
func (r *Composite) FindPackages(name string, constraint version.Constraint) ([]packages.Interface, error) {
	var all []packages.Interface
	for _, repo := range r.repos {
		found, err := repo.FindPackages(name, constraint)
		if err != nil {
			return nil, err
		}
		all = append(all, found...)
	}
	return all, nil
}

// LoadPackages asks every repository and merges the results, each found name once.
func (r *Composite) LoadPackages(req LoadRequest) (LoadResult, error) {
	var merged LoadResult
	seen := map[string]bool{}
	for _, repo := range r.repos {
		result, err := repo.LoadPackages(req)
		if err != nil {
			return LoadResult{}, err
		}
		merged.Packages = append(merged.Packages, result.Packages...)
		for _, name := range result.NamesFound {
			if !seen[name] {
				seen[name] = true
				merged.NamesFound = append(merged.NamesFound, name)
			}
		}
	}
	return merged, nil
}

// Search concatenates every repository's hits.
func (r *Composite) Search(query string, mode SearchMode, packageType *string) ([]SearchResult, error) {
	var all []SearchResult
	for _, repo := range r.repos {
		results, err := repo.Search(query, mode, packageType)
		if err != nil {
			return nil, err
		}
		all = append(all, results...)
	}
	return all, nil
}

// Packages concatenates every repository's packages.
func (r *Composite) Packages() ([]packages.Interface, error) {
	var all []packages.Interface
	for _, repo := range r.repos {
		pkgs, err := repo.Packages()
		if err != nil {
			return nil, err
		}
		all = append(all, pkgs...)
	}
	return all, nil
}

// Providers merges every repository's providers by name: a later repository's entry replaces an
// earlier one in place, as array_merge does with string keys.
func (r *Composite) Providers(name string) ([]Provider, error) {
	var all []Provider
	index := map[string]int{}
	for _, repo := range r.repos {
		providers, err := repo.Providers(name)
		if err != nil {
			return nil, err
		}
		for _, provider := range providers {
			if i, ok := index[provider.Name]; ok {
				all[i] = provider
				continue
			}
			index[provider.Name] = len(all)
			all = append(all, provider)
		}
	}
	return all, nil
}

// RemovePackage removes pkg from every writable repository.
func (r *Composite) RemovePackage(pkg packages.Interface) error {
	for _, repo := range r.repos {
		if writable, ok := repo.(interface {
			RemovePackage(packages.Interface) error
		}); ok {
			if err := writable.RemovePackage(pkg); err != nil {
				return err
			}
		}
	}
	return nil
}

// Count is the number of packages across the repositories.
func Count(repo Repository) (int, error) {
	pkgs, err := repo.Packages()
	return len(pkgs), err
}
