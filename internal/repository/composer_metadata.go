package repository

import (
	"errors"
	"strings"
	"sync"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/version"
)

// loadAsyncPackages loads v2 metadata files, the stable and ~dev file of each name, in parallel.
func (r *Composer) loadAsyncPackages(names []Wanted, acceptable map[string]bool, flags *phpjson.Array, alreadyLoaded map[string]map[string]bool, prefetch bool) (LoadResult, error) {
	if _, err := r.loadRootServerFile(nil); err != nil {
		return LoadResult{}, err
	}
	if r.lazyURL == "" {
		return LoadResult{}, errors.New("loadAsyncPackages only supports v2 protocol composer repos with a metadata-url")
	}
	files := r.metadataFiles(names, acceptable, flags)

	// Each file is downloaded and turned into packages in its own goroutine; results join in file order.
	type outcome struct {
		found bool
		pkgs  []packages.Interface
		err   error
	}
	outcomes := make([]outcome, len(files))
	var wg sync.WaitGroup
	for i, file := range files {
		if packages.IsPlatformPackage(file.realName) || file.realName == "__root__" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			found, pkgs, err := r.loadMetadataFile(file, acceptable, flags, alreadyLoaded, prefetch)
			outcomes[i] = outcome{found, pkgs, err}
		}()
	}
	wg.Wait()

	var result orderedSet
	var namesFound []string
	found := map[string]bool{}
	for i, file := range files {
		o := outcomes[i]
		if o.err != nil {
			return LoadResult{}, o.err
		}
		if !o.found {
			continue
		}
		if !found[file.realName] {
			found[file.realName] = true
			namesFound = append(namesFound, file.realName)
		}
		for _, pkg := range o.pkgs {
			if err := pkg.SetRepository(r); err != nil {
				return LoadResult{}, err
			}
			result.add(pkg)
			if alias, ok := pkg.(*packages.Alias); ok && !result.has(alias.AliasOf()) {
				if err := alias.AliasOf().SetRepository(r); err != nil {
					return LoadResult{}, err
				}
				result.add(alias.AliasOf())
			}
		}
	}
	return LoadResult{NamesFound: namesFound, Packages: result.list}, nil
}

// loadMetadataFile downloads one v2 metadata file and creates the packages of its acceptable versions
// that are not loaded yet. found is false when the file has no versions of the package. With prefetch,
// the files of those versions' requirements start downloading, as the pool builder asks for them next.
func (r *Composer) loadMetadataFile(file metadataFile, acceptable map[string]bool, flags *phpjson.Array, alreadyLoaded map[string]map[string]bool, prefetch bool) (bool, []packages.Interface, error) {
	data, source, err := r.fetchMetadata(file)
	if err != nil {
		return false, nil, err
	}
	versions, _ := phpjson.Path(data, "packages", file.realName).(*phpjson.Array)
	if data == nil || versions == nil {
		return false, nil, nil
	}
	var load []*phpjson.Array
	// consider keeps v when it is acceptable and not loaded yet; a transient v is copied before keeping.
	consider := func(v *phpjson.Array, transient bool) error {
		normalized, err := withNormalizedVersion(v)
		if err != nil {
			return err
		}
		if alreadyLoaded[file.realName][phpjson.ToString(normalized.Value("version_normalized"))] {
			return nil
		}
		ok, err := r.isVersionAcceptable(file.constraint, file.realName, normalized, acceptable, flags)
		if err != nil || !ok {
			return err
		}
		if transient && normalized == v {
			// Room for the notification URL loadMetadataFile adds.
			normalized = v.ShallowCloneWithRoom(1)
		}
		load = append(load, normalized)
		return nil
	}
	if data.Value("minified") == "composer/2.0" {
		err = eachExpanded(versions, func(v *phpjson.Array) error { return consider(v, true) })
	} else {
		for _, v := range versions.Values() {
			if err = consider(asArray(v), false); err != nil {
				break
			}
		}
	}
	if err != nil {
		return false, nil, err
	}
	if prefetch {
		r.fetchRequirements(load, acceptable, flags)
	}
	// The versions kept here come from this load's own decode or are its copies, so they take the
	// notification URL in place, as createPackages would on a copy.
	for _, v := range load {
		if !v.Isset("notification-url") {
			r.setNotificationURL(v)
		}
	}
	if len(load) == 0 {
		return true, nil, nil
	}
	pkgs, err := r.packagesFrom(load, source)
	return true, pkgs, err
}

// fetchMetadata returns a metadata file, waiting for its fetch when one started ahead.
func (r *Composer) fetchMetadata(file metadataFile) (*phpjson.Array, string, error) {
	r.fetchMu.Lock()
	f := r.ahead[file.name]
	delete(r.ahead, file.name)
	if r.fetched == nil {
		r.fetched = map[string]bool{}
	}
	r.fetched[file.name] = true
	r.fetchMu.Unlock()
	if f == nil {
		return r.startCachedAsyncDownload(file.name, file.realName)
	}
	<-f.done
	return f.data, f.source, f.err
}

// fetchRequirements starts fetching the metadata files of the versions' requirements that were not
// fetched yet, leaving out what the available-packages list excludes, as LoadPackages does. A file is
// fetched ahead once; a later load of it fetches it again, as before.
func (r *Composer) fetchRequirements(versions []*phpjson.Array, acceptable map[string]bool, flags *phpjson.Array) {
	var wanted []Wanted
	for _, v := range versions {
		requires, ok := v.Value("require").(*phpjson.Array)
		if !ok {
			continue
		}
		for _, key := range requires.Keys() {
			name := key.String()
			if packages.IsPlatformPackage(name) || r.hasAvailableList && !r.availableContains(phpjson.Lower(name)) {
				continue
			}
			wanted = append(wanted, Wanted{Name: name})
		}
	}
	r.fetchMu.Lock()
	defer r.fetchMu.Unlock()
	if r.fetched == nil {
		r.fetched = map[string]bool{}
	}
	for _, file := range r.metadataFiles(wanted, acceptable, flags) {
		if r.fetched[file.name] || packages.IsPlatformPackage(file.realName) {
			continue
		}
		if r.ahead == nil {
			r.ahead = map[string]*aheadFetch{}
		}
		r.fetched[file.name] = true
		f := &aheadFetch{done: make(chan struct{})}
		r.ahead[file.name] = f
		go func() {
			defer close(f.done)
			f.data, f.source, f.err = r.startCachedAsyncDownload(file.name, file.realName)
		}()
	}
}

type metadataFile struct {
	name, realName string
	constraint     version.Constraint
}

// metadataFiles lists the files to fetch: each name, then "name~dev" when dev versions are acceptable.
// A request for dev stability only skips the stable file.
func (r *Composer) metadataFiles(names []Wanted, acceptable map[string]bool, flags *phpjson.Array) []metadataFile {
	type entry struct {
		name       string
		constraint version.Constraint
		removed    bool
	}
	var entries []*entry
	index := map[string]*entry{}
	set := func(name string, constraint version.Constraint) {
		if e, ok := index[name]; ok {
			e.constraint, e.removed = constraint, false
			return
		}
		e := &entry{name: name, constraint: constraint}
		index[name] = e
		entries = append(entries, e)
	}
	for _, w := range names {
		set(w.Name, w.Constraint)
	}
	devOnly := acceptable["dev"] && len(acceptable) == 1 && flags.Len() == 0
	for _, w := range names {
		if acceptable == nil || flags == nil || packages.IsPackageAcceptable(acceptable, flags, []string{w.Name}, "dev") {
			set(w.Name+"~dev", w.Constraint)
		}
		if devOnly {
			index[w.Name].removed = true
		}
	}
	var files []metadataFile
	for _, e := range entries {
		if e.removed {
			continue
		}
		name := phpjson.Lower(e.name)
		real := name
		if loc := devSuffix.FindStringIndex(name); loc != nil {
			real = name[:loc[0]] + name[loc[0]+4:]
		}
		files = append(files, metadataFile{name: name, realName: real, constraint: e.constraint})
	}
	return files
}

// startCachedAsyncDownload fetches one v2 metadata file, reusing the cached copy when the server
// answers 304. It returns no data when the file does not describe the package.
func (r *Composer) startCachedAsyncDownload(fileName, packageName string) (*phpjson.Array, string, error) {
	name := phpjson.Lower(fileName)
	url := strings.ReplaceAll(r.lazyURL, "%package%", name)
	cacheKey := "provider-" + strings.ReplaceAll(name, "/", "~") + ".json"
	var cached *phpjson.Array
	lastModified := ""
	if contents, ok := r.cache.Read(cacheKey); ok && len(contents) > 0 && string(contents) != "0" {
		cached = decodeArray(contents)
		lastModified, _ = cached.Value("last-modified").(string)
	}
	f, err := r.asyncFetchFile(url, cacheKey, lastModified)
	if err != nil {
		return nil, "", err
	}
	source := "downloaded file (" + transport.Sanitize(url) + ")"
	data := f.data
	if f.fresh {
		source = "cached file (" + cacheKey + " originating from " + transport.Sanitize(url) + ")"
		data = cached
	}
	if data == nil || phpjson.Path(data, "packages", packageName) == nil && data.Value("security-advisories") == nil && data.Value("filter") == nil {
		return nil, source, nil
	}
	return data, source, nil
}

func (r *Composer) isVersionAcceptable(constraint version.Constraint, name string, data *phpjson.Array, acceptable map[string]bool, flags *phpjson.Array) (bool, error) {
	versions := []string{phpjson.ToString(data.Value("version_normalized"))}
	alias, err := packages.BranchAlias(data)
	if err != nil {
		return false, err
	}
	if alias != "" {
		versions = append(versions, alias)
	}
	for _, v := range versions {
		if acceptable != nil && flags != nil && !packages.IsPackageAcceptable(acceptable, flags, []string{name}, version.ParseStability(v)) {
			continue
		}
		if constraint != nil && !version.Match(constraint, version.OpEQ, v) {
			continue
		}
		return true, nil
	}
	return false, nil
}
