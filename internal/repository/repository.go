// Package repository holds Composer's package repositories: where package versions come from and how
// they are found.
package repository

import (
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/version"
)

// SearchMode is RepositoryInterface's SEARCH_* constant.
type SearchMode int

const (
	// SearchFulltext matches the query's words against names, keywords and descriptions.
	SearchFulltext SearchMode = iota
	// SearchName matches a regular expression against package names.
	SearchName
	// SearchVendor matches a regular expression against vendor names.
	SearchVendor
)

// SearchResult is one search hit. Abandoned is nil, true, or the replacement package's name. Raw holds
// the whole entry when a repository's search API returned it.
type SearchResult struct {
	Name        string
	Description *string
	Abandoned   any
	Raw         *phpjson.Array
}

// Provider is a package that provides a requested name, as getProviders returns it.
type Provider struct {
	Name        string
	Description *string
	Type        string
}

// Wanted is one entry of loadPackages' name map. A nil constraint accepts every version.
type Wanted struct {
	Name       string
	Constraint version.Constraint
}

// LoadRequest is what loadPackages takes: the wanted names, the stability rules, and the versions
// already loaded from higher-priority repositories, by name then normalized version.
type LoadRequest struct {
	Names         []Wanted
	Acceptable    map[string]bool
	Flags         *phpjson.Array
	AlreadyLoaded map[string]map[string]bool
	// Prefetch tells repositories that the caller loads the requirements of what it gets next, so
	// they may start fetching those ahead.
	Prefetch bool
}

// LoadResult lists the names a repository knows and the packages it loaded for them.
type LoadResult struct {
	NamesFound []string
	Packages   []packages.Interface
}

// Repository is Composer's RepositoryInterface.
type Repository interface {
	packages.Repository
	Packages() ([]packages.Interface, error)
	HasPackage(pkg packages.Interface) (bool, error)
	FindPackage(name string, constraint version.Constraint) (packages.Interface, error)
	FindPackages(name string, constraint version.Constraint) ([]packages.Interface, error)
	LoadPackages(req LoadRequest) (LoadResult, error)
	Search(query string, mode SearchMode, packageType *string) ([]SearchResult, error)
	Providers(name string) ([]Provider, error)
}

func matchesVersion(constraint version.Constraint, normalized string) bool {
	return constraint == nil || constraint.Matches(version.NewSingle(version.OpEQ, normalized))
}

// orderedSet keeps packages in insertion order without duplicates, as Composer's spl_object_id maps do.
type orderedSet struct {
	list []packages.Interface
	seen map[packages.Interface]bool
}

func (s *orderedSet) add(pkg packages.Interface) {
	if s.seen == nil {
		s.seen = map[packages.Interface]bool{}
	}
	if !s.seen[pkg] {
		s.seen[pkg] = true
		s.list = append(s.list, pkg)
	}
}

func (s *orderedSet) has(pkg packages.Interface) bool { return s.seen[pkg] }
