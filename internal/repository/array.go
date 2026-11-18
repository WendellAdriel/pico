package repository

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/version"
)

// Array is Composer's ArrayRepository: packages held in memory. Repositories that load packages lazily
// embed it and set its owner and loader.
type Array struct {
	// owner is the repository packages record as theirs; the Array itself when nil.
	owner packages.Repository
	// load fills the packages on first use, as ArrayRepository::initialize.
	load        func() error
	packages    []packages.Interface
	initialized bool
	byUnique    map[string]bool
}

// NewArray holds the given packages.
func NewArray(pkgs ...packages.Interface) (*Array, error) {
	r := &Array{}
	for _, pkg := range pkgs {
		if err := r.AddPackage(pkg); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// Name is "array repo (defining N packages)", singular only for one package as in Composer.
func (r *Array) Name() string {
	count, _ := r.Count()
	plural := ""
	if count > 1 {
		plural = "s"
	}
	return "array repo (defining " + strconv.Itoa(count) + " package" + plural + ")"
}

func (r *Array) self() packages.Repository {
	if r.owner != nil {
		return r.owner
	}
	return r
}

func (r *Array) initialize() error {
	if r.initialized {
		return nil
	}
	r.initialized = true
	if r.load != nil {
		return r.load()
	}
	return nil
}

// Packages lists every package and alias in the repository.
func (r *Array) Packages() ([]packages.Interface, error) {
	if err := r.initialize(); err != nil {
		return nil, err
	}
	return r.packages, nil
}

// Count is the number of packages and aliases.
func (r *Array) Count() (int, error) {
	pkgs, err := r.Packages()
	return len(pkgs), err
}

// AddPackage adds a package, and the package an alias points at when that has no repository yet.
func (r *Array) AddPackage(pkg packages.Interface) error {
	if err := r.initialize(); err != nil {
		return err
	}
	if err := pkg.SetRepository(r.self()); err != nil {
		return err
	}
	r.packages = append(r.packages, pkg)
	r.byUnique = nil
	if alias, ok := pkg.(*packages.Alias); ok && alias.AliasOf().Repository() == nil {
		return r.AddPackage(alias.AliasOf())
	}
	return nil
}

// RemovePackage removes the first package with the same name and version.
func (r *Array) RemovePackage(pkg packages.Interface) error {
	pkgs, err := r.Packages()
	if err != nil {
		return err
	}
	id := packages.UniqueName(pkg)
	for i, candidate := range pkgs {
		if packages.UniqueName(candidate) == id {
			r.packages = append(pkgs[:i:i], pkgs[i+1:]...)
			r.byUnique = nil
			return nil
		}
	}
	return nil
}

// HasPackage reports whether a package with the same name and version is in the repository.
func (r *Array) HasPackage(pkg packages.Interface) (bool, error) {
	if r.byUnique == nil {
		pkgs, err := r.Packages()
		if err != nil {
			return false, err
		}
		r.byUnique = make(map[string]bool, len(pkgs))
		for _, candidate := range pkgs {
			r.byUnique[packages.UniqueName(candidate)] = true
		}
	}
	return r.byUnique[packages.UniqueName(pkg)], nil
}

// FindPackage returns the first package with the name whose version matches the constraint.
func (r *Array) FindPackage(name string, constraint version.Constraint) (packages.Interface, error) {
	found, err := r.FindPackages(name, constraint)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return found[0], nil
}

// FindPackages returns the packages with the name whose versions match the constraint, if any.
func (r *Array) FindPackages(name string, constraint version.Constraint) ([]packages.Interface, error) {
	pkgs, err := r.Packages()
	if err != nil {
		return nil, err
	}
	name = asciiLower(name)
	var found []packages.Interface
	for _, pkg := range pkgs {
		if pkg.Name() == name && matchesVersion(constraint, pkg.Version()) {
			found = append(found, pkg)
		}
	}
	return found, nil
}

// LoadPackages selects the wanted packages that match their constraint and stability and were not
// loaded already, plus the aliases of selected packages.
func (r *Array) LoadPackages(req LoadRequest) (LoadResult, error) {
	pkgs, err := r.Packages()
	if err != nil {
		return LoadResult{}, err
	}
	return loadFrom(pkgs, req), nil
}

func loadFrom(pkgs []packages.Interface, req LoadRequest) LoadResult {
	wanted := make(map[string]version.Constraint, len(req.Names))
	known := make(map[string]bool, len(req.Names))
	for _, w := range req.Names {
		wanted[w.Name] = w.Constraint
		known[w.Name] = true
	}
	var result orderedSet
	var namesFound []string
	found := map[string]bool{}
	for _, pkg := range pkgs {
		name := pkg.Name()
		if !known[name] {
			continue
		}
		if matchesVersion(wanted[name], pkg.Version()) &&
			packages.IsPackageAcceptable(req.Acceptable, req.Flags, pkg.Names(true), pkg.Stability()) &&
			!req.AlreadyLoaded[name][pkg.Version()] {
			result.add(pkg)
			if alias, ok := pkg.(*packages.Alias); ok {
				result.add(alias.AliasOf())
			}
		}
		if !found[name] {
			found[name] = true
			namesFound = append(namesFound, name)
		}
	}
	for _, pkg := range pkgs {
		if alias, ok := pkg.(*packages.Alias); ok && result.has(alias.AliasOf()) {
			result.add(pkg)
		}
	}
	return LoadResult{NamesFound: namesFound, Packages: result.list}
}

// Search finds packages by name, or for full-text searches also by keywords and description. Name and
// vendor searches take a regular expression; full-text searches take words.
func (r *Array) Search(query string, mode SearchMode, packageType *string) ([]SearchResult, error) {
	pkgs, err := r.Packages()
	if err != nil {
		return nil, err
	}
	regex, err := searchRegexp(query, mode == SearchFulltext)
	if err != nil {
		return nil, err
	}
	var results []SearchResult
	seen := map[string]bool{}
	for _, pkg := range pkgs {
		name := pkg.Name()
		if mode == SearchVendor {
			name, _, _ = strings.Cut(name, "/")
		}
		if seen[name] || packageType != nil && pkg.Data().PackageType() != *packageType {
			continue
		}
		data := pkg.Data()
		complete := data.Kind != packages.KindPackage
		matched := regex.MatchString(name) || mode == SearchFulltext && complete && regex.MatchString(searchText(data))
		if !matched {
			continue
		}
		seen[name] = true
		if mode == SearchVendor {
			results = append(results, SearchResult{Name: name})
			continue
		}
		result := SearchResult{Name: pkg.PrettyName()}
		if complete {
			result.Description = data.Description
			if data.IsAbandoned() {
				result.Abandoned = true
				if replacement, ok := data.ReplacementPackage(); ok && replacement != "" && replacement != "0" {
					result.Abandoned = replacement
				}
			}
		}
		results = append(results, result)
	}
	return results, nil
}

// searchText is implode(' ', (array) getKeywords()).' '.getDescription().
func searchText(p *packages.Package) string {
	var words []string
	if p.Keywords != nil {
		for _, keyword := range p.Keywords.Values() {
			words = append(words, phpjson.ToString(keyword))
		}
	}
	description := ""
	if p.Description != nil {
		description = *p.Description
	}
	return strings.Join(words, " ") + " " + description
}

var whitespace = lazyregexp.New(`[ \t\n\v\f\r]+`)

// searchRegexp is '{(?:'.implode('|', Preg::split('{\s+}', $query)).')}i', quoting the words of
// full-text queries first.
func searchRegexp(query string, quote bool) (*regexp.Regexp, error) {
	parts := whitespace.Split(query, -1)
	if !quote {
		return regexp.Compile(`(?i)(?:` + strings.Join(parts, "|") + `)`)
	}
	for i, part := range parts {
		parts[i] = packages.FoldASCII(regexp.QuoteMeta(part))
	}
	return regexp.Compile(`(?:` + strings.Join(parts, "|") + `)`)
}

// Providers lists, once per name, the packages that provide the given name.
func (r *Array) Providers(name string) ([]Provider, error) {
	pkgs, err := r.Packages()
	if err != nil {
		return nil, err
	}
	var result []Provider
	seen := map[string]bool{}
	for _, candidate := range pkgs {
		if seen[candidate.Name()] {
			continue
		}
		for _, link := range candidate.Links(packages.Provide) {
			if link.Target == name {
				seen[candidate.Name()] = true
				result = append(result, providerOf(candidate))
				break
			}
		}
	}
	return result, nil
}

func providerOf(pkg packages.Interface) Provider {
	data := pkg.Data()
	provider := Provider{Name: pkg.Name(), Type: data.PackageType()}
	if data.Kind != packages.KindPackage {
		provider.Description = data.Description
	}
	return provider
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}
