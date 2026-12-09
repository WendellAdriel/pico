package repository

import (
	"fmt"
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

func (r *Composer) hasProvidersCheck() (bool, error) {
	if _, err := r.loadRootServerFile(nil); err != nil {
		return false, err
	}
	return r.hasProviders, nil
}

// Providers lists the packages that provide a name, from the providers API when the repository has one.
func (r *Composer) Providers(name string) ([]Provider, error) {
	if _, err := r.loadRootServerFile(nil); err != nil {
		return nil, err
	}
	var result []Provider
	if r.providersAPI != "" {
		api, err := r.getJSONAllow404(strings.ReplaceAll(r.providersAPI, "%package%", name))
		if err != nil || api == nil {
			return result, err
		}
		providers, _ := api.Value("providers").(*phpjson.Array)
		if providers != nil {
			for _, value := range providers.Values() {
				row := asArray(value)
				provider := Provider{Name: phpjson.ToString(row.Value("name")), Type: phpjson.ToString(row.Value("type"))}
				if description, ok := row.Value("description").(string); ok {
					provider.Description = &description
				}
				result = mergeProvider(result, provider)
			}
		}
		return result, nil
	}
	partial, err := r.partialPackages()
	if err != nil {
		return nil, err
	}
	if partial {
		seen := map[string]bool{}
		for _, pkgName := range r.partialNames {
			for _, candidate := range r.partialByName[pkgName] {
				candidateName := phpjson.ToString(candidate.Value("name"))
				provide, _ := candidate.Value("provide").(*phpjson.Array)
				if seen[candidateName] || provide == nil || !provide.Isset(name) {
					continue
				}
				seen[candidateName] = true
				description := ""
				if d := candidate.Value("description"); d != nil {
					description = phpjson.ToString(d)
				}
				result = append(result, Provider{Name: candidateName, Description: &description, Type: phpjson.ToString(candidate.Value("type"))})
			}
		}
	}
	if r.initialized && len(r.packages) > 0 {
		inline, err := r.Array.Providers(name)
		if err != nil {
			return nil, err
		}
		for _, provider := range inline {
			result = mergeProvider(result, provider)
		}
	}
	return result, nil
}

// mergeProvider is array_merge on name keys: a later entry replaces an earlier one in place.
func mergeProvider(list []Provider, provider Provider) []Provider {
	for i, existing := range list {
		if existing.Name == provider.Name {
			list[i] = provider
			return list
		}
	}
	return append(list, provider)
}

func (r *Composer) providerNames() ([]string, error) {
	data, err := r.loadRootServerFile(nil)
	if err != nil {
		return nil, err
	}
	if r.providerListing == nil && data != nil {
		if err := r.loadProviderListings(data); err != nil {
			return nil, err
		}
	}
	if r.lazyURL != "" {
		return nil, nil
	}
	if r.providersURL != "" && r.providerListing != nil {
		names := make([]string, 0, r.providerListing.Len())
		for _, key := range r.providerListing.Keys() {
			names = append(names, key.String())
		}
		return names, nil
	}
	return nil, nil
}

// whatProvides loads one package's versions from inline partial data or a v1 provider file.
func (r *Composer) whatProvides(name string, acceptable map[string]bool, flags *phpjson.Array, alreadyLoaded map[string]map[string]bool) ([]packages.Interface, error) {
	partial, err := r.partialPackages()
	if err != nil {
		return nil, err
	}
	var versionsData []*phpjson.Array
	source := ""
	loadingPartial := partial && r.partialByName[name] != nil
	if loadingPartial {
		versionsData = r.partialByName[name]
		source = "root file (" + transport.Sanitize(r.packagesJSONURL()) + ")"
	} else {
		if packages.IsPlatformPackage(name) || name == "__root__" {
			return nil, nil
		}
		if r.providerListing == nil {
			data, err := r.loadRootServerFile(nil)
			if err != nil {
				return nil, err
			}
			if data != nil {
				if err := r.loadProviderListings(data); err != nil {
					return nil, err
				}
			}
		}
		listed := r.providerListing != nil && r.providerListing.Isset(name)
		var url, hash string
		cacheKey := "provider-" + strings.ReplaceAll(name, "/", "$") + ".json"
		useLastModified := false
		switch {
		case r.lazyURL != "" && !listed:
			url = strings.ReplaceAll(r.lazyURL, "%package%", name)
			useLastModified = true
		case r.providersURL != "":
			if !listed {
				return nil, nil
			}
			hash = phpjson.ToString(phpjson.Path(r.providerListing, name, "sha256"))
			url = strings.NewReplacer("%package%", name, "%hash%", hash).Replace(r.providersURL)
		default:
			return nil, nil
		}
		cachedSource := "cached file (" + cacheKey + " originating from " + transport.Sanitize(url) + ")"
		var data *phpjson.Array
		if !useLastModified && hash != "" {
			if sum, ok := r.cache.SHA256(cacheKey); ok && sum == hash {
				contents, _ := r.cache.Read(cacheKey)
				data = decodeArray(contents)
				source = cachedSource
			}
		} else if useLastModified {
			if contents, ok := r.cache.Read(cacheKey); ok && len(contents) > 0 && string(contents) != "0" {
				cached := decodeArray(contents)
				if alreadyLoaded[name] != nil {
					data, source = cached, cachedSource
				} else if lastModified, ok := cached.Value("last-modified").(string); ok {
					fresh, response, err := r.fetchFileIfLastModified(url, cacheKey, lastModified)
					if err != nil {
						return nil, err
					}
					if fresh {
						data, source = cached, cachedSource
					} else {
						data, source = response, "downloaded file ("+transport.Sanitize(url)+")"
					}
				}
			}
		}
		if data == nil || data.Len() == 0 {
			data, err = r.fetchFile(url, cacheKey, hash, useLastModified)
			source = "downloaded file (" + transport.Sanitize(url) + ")"
			if status := transport.StatusCode(err); err != nil && r.lazyURL != "" && (status == 404 || status == 499) {
				if status == 499 {
					ui.Report(r.io, ui.Normal, ui.Warning("<error><warning>"+err.Error()+"</warning></error>", "A package lookup failed", ui.Escape(err.Error())))
				}
				data, err = phpjson.Pair("packages", phpjson.NewArray()), nil
				source = "not-found file (" + transport.Sanitize(url) + ")"
			}
			if err != nil {
				return nil, err
			}
		}
		pkgs, _ := data.Value("packages").(*phpjson.Array)
		if pkgs != nil {
			for _, versions := range pkgs.Values() {
				if list, ok := versions.(*phpjson.Array); ok {
					for _, v := range list.Values() {
						versionsData = append(versionsData, asArray(v))
					}
				}
			}
		}
	}

	type toLoad struct {
		key  string
		data *phpjson.Array
	}
	var load []toLoad
	byUID := map[string]bool{}
	next := 0
	for _, v := range versionsData {
		normalizedName := phpjson.Lower(phpjson.ToString(v.Value("name")))
		if normalizedName != name {
			continue
		}
		if !loadingPartial && partial && r.partialByName[normalizedName] != nil {
			continue
		}
		uid := v.Value("uid")
		uidKey := phpjson.ToString(uid)
		if uid != nil && byUID[uidKey] {
			continue
		}
		v, err := withNormalizedVersion(v)
		if err != nil {
			return nil, err
		}
		if alreadyLoaded[name][phpjson.ToString(v.Value("version_normalized"))] {
			continue
		}
		acceptable, err := r.isVersionAcceptable(nil, normalizedName, v, acceptable, flags)
		if err != nil {
			return nil, err
		}
		if !acceptable {
			continue
		}
		if uid == nil {
			uidKey = fmt.Sprint(next)
			next++
		} else {
			byUID[uidKey] = true
		}
		load = append(load, toLoad{uidKey, v})
	}
	data := make([]*phpjson.Array, len(load))
	for i, entry := range load {
		data[i] = entry.data
	}
	loaded, err := r.createPackages(data, source)
	if err != nil {
		return nil, err
	}
	var result []packages.Interface
	for _, pkg := range loaded {
		if err := pkg.SetRepository(r); err != nil {
			return nil, err
		}
		if alias, ok := pkg.(*packages.Alias); ok {
			if err := alias.AliasOf().SetRepository(r); err != nil {
				return nil, err
			}
			result = append(result, alias.AliasOf(), alias)
		} else {
			result = append(result, pkg)
		}
	}
	return result, nil
}

func (r *Composer) partialPackages() (bool, error) {
	if r.hasPartialPackages && !r.partialLoaded {
		if err := r.initializePartialPackages(); err != nil {
			return false, err
		}
	}
	return r.hasPartialPackages, nil
}

func (r *Composer) initializePartialPackages() error {
	data, err := r.loadRootServerFile(nil)
	if err != nil || data == nil {
		return err
	}
	r.partialLoaded = true
	r.partialByName = map[string][]*phpjson.Array{}
	pkgs := asArray(data.Value("packages"))
	for _, key := range pkgs.Keys() {
		versions, _ := pkgs.Get(key)
		list, _ := versions.(*phpjson.Array)
		if list == nil {
			continue
		}
		for _, value := range list.Values() {
			v := asArray(value)
			name := phpjson.Lower(phpjson.ToString(v.Value("name")))
			if r.partialByName[name] == nil {
				r.partialNames = append(r.partialNames, name)
			}
			r.partialByName[name] = append(r.partialByName[name], v)
			if !r.warnedPackageIndex && name != phpjson.Lower(key.String()) {
				r.warn(keyMismatchNotice(fmt.Sprintf("<warning>Warning: the packages key '%s' doesn't match the name defined in the package metadata '%s' in repository %s</warning>", key.String(), phpjson.ToString(v.Value("name")), r.baseURL),
					key.String(), phpjson.ToString(v.Value("name")), r.baseURL))
				r.warnedPackageIndex = true
			}
		}
	}
	r.rootData = nil
	return nil
}

func (r *Composer) availableContains(name string) bool {
	if r.availablePackages[name] {
		return true
	}
	for _, pattern := range r.availablePatterns {
		if pattern.MatchString(name) {
			return true
		}
	}
	return false
}

func (r *Composer) loadProviderListings(data *phpjson.Array) error {
	if providers, ok := data.Value("providers").(*phpjson.Array); ok {
		if r.providerListing == nil {
			r.providerListing = phpjson.NewObject()
		}
		r.providerListing = phpjson.Merge(r.providerListing, providers)
	}
	includes, _ := data.Value("provider-includes").(*phpjson.Array)
	if r.providersURL == "" || includes == nil {
		return nil
	}
	for _, key := range includes.Keys() {
		include := key.String()
		meta, _ := includes.Get(key)
		hash := phpjson.ToString(phpjson.Path(meta, "sha256"))
		url := r.baseURL + "/" + strings.ReplaceAll(include, "%hash%", hash)
		cacheKey := strings.NewReplacer("%hash%", "", "$", "").Replace(include)
		var included *phpjson.Array
		if sum, ok := r.cache.SHA256(cacheKey); ok && sum == hash {
			contents, _ := r.cache.Read(cacheKey)
			included = decodeArray(contents)
		} else {
			var err error
			if included, err = r.fetchFile(url, cacheKey, hash, false); err != nil {
				return err
			}
		}
		if err := r.loadProviderListings(asArray(included)); err != nil {
			return err
		}
	}
	return nil
}

// loadIncludes collects the package versions of a v1 root file and the files it includes.
func (r *Composer) loadIncludes(data *phpjson.Array) ([]*phpjson.Array, error) {
	var versions []*phpjson.Array
	if !data.Isset("packages") && !data.Isset("includes") {
		for _, value := range data.Values() {
			if list, ok := phpjson.Path(value, "versions").(*phpjson.Array); ok {
				for _, v := range list.Values() {
					versions = append(versions, asArray(v))
				}
			}
		}
		return versions, nil
	}
	if pkgs, ok := data.Value("packages").(*phpjson.Array); ok {
		for _, key := range pkgs.Keys() {
			list, _ := pkgs.Get(key)
			entries, _ := list.(*phpjson.Array)
			if entries == nil {
				continue
			}
			for _, value := range entries.Values() {
				v := asArray(value)
				versions = append(versions, v)
				name := phpjson.ToString(v.Value("name"))
				if !r.warnedPackageIndex && phpjson.Lower(key.String()) != phpjson.Lower(name) {
					r.warnedPackageIndex = true
					r.warn(keyMismatchNotice(fmt.Sprintf("<warning>Warning: the packages key '%s' doesn't match the name defined in the package metadata '%s' in repository %s</warning>", key.String(), name, r.baseURL),
						key.String(), name, r.baseURL))
				}
			}
		}
	}
	if includes, ok := data.Value("includes").(*phpjson.Array); ok {
		for _, key := range includes.Keys() {
			include := key.String()
			meta, _ := includes.Get(key)
			var included *phpjson.Array
			sha1, hasSHA1 := phpjson.Path(meta, "sha1").(string)
			if sum, ok := r.cache.SHA1(include); hasSHA1 && ok && sum == sha1 {
				contents, _ := r.cache.Read(include)
				included = decodeArray(contents)
			} else {
				var err error
				if included, err = r.fetchFile(r.baseURL+"/"+include, include, "", false); err != nil {
					return nil, err
				}
			}
			more, err := r.loadIncludes(asArray(included))
			if err != nil {
				return nil, err
			}
			versions = append(versions, more...)
		}
	}
	return versions, nil
}
