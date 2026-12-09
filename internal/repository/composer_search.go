package repository

import (
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpurl"
)

// PackageNames lists the package names, optionally only those matching a "*" pattern.
func (r *Composer) PackageNames(filter string) ([]string, error) {
	hasProviders, err := r.hasProvidersCheck()
	if err != nil {
		return nil, err
	}
	keep := func(names []string) []string { return names }
	if filter != "" {
		pattern := packages.NameToRegexp(filter)
		keep = func(names []string) []string {
			var kept []string
			for _, name := range names {
				if pattern.MatchString(name) {
					kept = append(kept, name)
				}
			}
			return kept
		}
	}
	if r.lazyURL != "" {
		if r.availablePackages != nil {
			return keep(r.availableNames), nil
		}
		if r.listURL != "" {
			return r.loadPackageList(filter)
		}
		partial, err := r.partialPackages()
		if err != nil {
			return nil, err
		}
		if partial && r.partialByName != nil {
			return keep(r.partialNames), nil
		}
		return nil, nil
	}
	if hasProviders {
		names, err := r.providerNames()
		return keep(names), err
	}
	pkgs, err := r.Packages()
	if err != nil {
		return nil, err
	}
	names := make([]string, len(pkgs))
	for i, pkg := range pkgs {
		names[i] = pkg.PrettyName()
	}
	return keep(names), nil
}

const listCacheAge = 600 * time.Second

func (r *Composer) cachedList(key string) ([]string, bool) {
	if age, ok := r.cache.Age(key); ok && age < listCacheAge {
		if data, ok := r.cache.Read(key); ok {
			return strings.Split(string(data), "\n"), true
		}
	}
	return nil, false
}

func (r *Composer) vendorNames() ([]string, error) {
	if names, ok := r.cachedList("vendor-list.txt"); ok {
		return names, nil
	}
	names, err := r.PackageNames("")
	if err != nil {
		return nil, err
	}
	var vendors []string
	seen := map[string]bool{}
	for _, name := range names {
		vendor, _, _ := strings.Cut(name, "/")
		if !seen[vendor] {
			seen[vendor] = true
			vendors = append(vendors, vendor)
		}
	}
	if !r.cache.ReadOnly() {
		r.cache.Write("vendor-list.txt", []byte(strings.Join(vendors, "\n")))
	}
	return vendors, nil
}

func (r *Composer) loadPackageList(filter string) ([]string, error) {
	if filter != "" {
		result, err := r.getJSON(r.listURL + "?filter=" + phpurl.URLEncode(filter))
		if err != nil {
			return nil, err
		}
		return stringList(result.Value("packageNames")), nil
	}
	if names, ok := r.cachedList("package-list.txt"); ok {
		return names, nil
	}
	result, err := r.getJSON(r.listURL)
	if err != nil {
		return nil, err
	}
	names := stringList(result.Value("packageNames"))
	if !r.cache.ReadOnly() {
		r.cache.Write("package-list.txt", []byte(strings.Join(names, "\n")))
	}
	return names, nil
}

// Search uses the repository's search API for full-text searches when it has one, and package names
// otherwise.
func (r *Composer) Search(query string, mode SearchMode, packageType *string) ([]SearchResult, error) {
	maxAge := 600
	if _, err := r.loadRootServerFile(&maxAge); err != nil {
		return nil, err
	}
	if r.searchURL != "" && mode == SearchFulltext {
		typ := ""
		if packageType != nil {
			typ = *packageType
		}
		url := strings.NewReplacer("%query%", phpurl.URLEncode(query), "%type%", typ).Replace(r.searchURL)
		search, err := r.getJSON(url)
		if err != nil {
			return nil, err
		}
		results, _ := search.Value("results").(*phpjson.Array)
		var out []SearchResult
		if results == nil {
			return out, nil
		}
		for _, value := range results.Values() {
			row := asArray(value)
			if phpjson.Truthy(row.Value("virtual")) {
				continue
			}
			out = append(out, remoteResult(row))
		}
		return out, nil
	}
	if mode == SearchVendor {
		vendors, err := r.vendorNames()
		if err != nil {
			return nil, err
		}
		return r.grepNames(query, vendors)
	}
	hasProviders, err := r.hasProvidersCheck()
	if err != nil {
		return nil, err
	}
	if hasProviders || r.lazyURL != "" {
		if m := vendorPrefixQuery.FindStringSubmatch(query); m != nil && r.listURL != "" {
			result, err := r.getJSON(r.listURL + "?vendor=" + phpurl.URLEncode(m[2]) + "&filter=" + phpurl.URLEncode(m[1]+"*"))
			if err != nil {
				return nil, err
			}
			var out []SearchResult
			for _, name := range stringList(result.Value("packageNames")) {
				out = append(out, SearchResult{Name: name, Description: new(string)})
			}
			return out, nil
		}
		names, err := r.PackageNames("")
		if err != nil {
			return nil, err
		}
		return r.grepNames(query, names)
	}
	return r.Array.Search(query, mode, packageType)
}

func (r *Composer) grepNames(query string, names []string) ([]SearchResult, error) {
	regex, err := searchRegexp(query, false)
	if err != nil {
		return nil, err
	}
	var out []SearchResult
	for _, name := range names {
		if regex.MatchString(name) {
			out = append(out, SearchResult{Name: name, Description: new(string)})
		}
	}
	return out, nil
}

// remoteResult keeps a search API result's fields; Raw holds the whole entry.
func remoteResult(row *phpjson.Array) SearchResult {
	result := SearchResult{Name: phpjson.ToString(row.Value("name")), Raw: row}
	if description, ok := row.Value("description").(string); ok {
		result.Description = &description
	}
	if abandoned := row.Value("abandoned"); abandoned != nil {
		result.Abandoned = abandoned
	}
	return result
}
