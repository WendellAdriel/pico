package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/WendellAdriel/pico/internal/advisory"
	"github.com/WendellAdriel/pico/internal/filterlist"

	"github.com/WendellAdriel/pico/internal/cache"
	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpurl"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// SecurityError is RepositorySecurityException: metadata that does not match its published hash.
type SecurityError struct{ Message string }

func (e *SecurityError) Error() string { return e.Message }

func (e *SecurityError) Card() ui.Card {
	return ui.Card{Tone: ui.ToneError, Title: "Repository metadata failed its check", Body: []string{ui.Escape(e.Message)}}
}

// Downloader is what a Composer repository needs from transport.Downloader.
type Downloader interface {
	Get(ctx context.Context, url string, opts transport.Options) (*transport.Response, error)
	OutputWarnings(url string, data any) bool
}

// FileEvents dispatches pre-file-download and post-file-download for metadata, as ComposerRepository
// does with its event dispatcher.
type FileEvents interface {
	// PreFileDownload returns the URL to fetch and the transport options, nil when unchanged.
	PreFileDownload(repo *Composer, url string) (string, *phpjson.Array, error)
	PostFileDownload(repo *Composer, url string, checksum *string, resp *transport.Response) error
}

// Composer is ComposerRepository: a repository served as packages.json, in the v1 layout (inline
// packages, includes, provider hashes) or the v2 layout (per-package metadata-url files).
//
// Security advisories and filter lists, which the same root file can announce, live in composer_policy.go.
type Composer struct {
	Array

	ctx        context.Context
	repoConfig *phpjson.Array
	rawOptions *phpjson.Array
	options    transport.Options
	url        string
	baseURL    string
	io         transport.IO
	dl         Downloader
	// events gives the file events once plugins load; nil or a nil result dispatches none.
	events func() FileEvents
	cache  *cache.Cache
	loader packages.Loader

	allowSSLDowngrade    bool
	requirePublishedTime bool

	rootLoaded   bool
	rootData     *phpjson.Array // nil once initializePartialPackages consumed it
	notifyURL    *string
	searchURL    string
	providersAPI string
	providersURL string
	listURL      string
	lazyURL      string
	hasProviders bool

	hasAvailableList  bool
	availableNames    []string
	availablePackages map[string]bool
	availablePatterns []*regexp.Regexp
	providerListing   *phpjson.Array
	sourceMirrors     map[string]*phpjson.Array
	distMirrors       *phpjson.Array

	hasPartialPackages bool
	partialLoaded      bool
	partialNames       []string
	partialByName      map[string][]*phpjson.Array
	warnedPackageIndex bool

	mu               sync.Mutex
	degradedMode     bool
	freshMetadata    map[string]bool
	packagesNotFound map[string]bool

	// advisories and filter are the root file's security-advisories and filter keys; userFilter is the
	// repository config's filter key.
	advisories         *advisoryConfig
	advisoryAPIResults map[string][]*advisory.Advisory
	filter             *filterlist.RepositoryInfo
	userFilter         userFilter

	// fetchMu guards the metadata files fetched ahead of their load, and every file name fetched so far.
	fetchMu sync.Mutex
	ahead   map[string]*aheadFetch
	fetched map[string]bool
}

// aheadFetch is a metadata file download started before the pool builder asked for it.
type aheadFetch struct {
	done   chan struct{}
	data   *phpjson.Array
	source string
	err    error
}

var (
	hasScheme         = lazyregexp.New(`^[A-Za-z0-9_.]+\??://`)
	packagistOrg      = lazyregexp.New(`^([hH][tT][tT][pP][sS]?)://[pP][aA][cC][kK][aA][gG][iI][sS][tT]\.[oO][rR][gG]/?\n?$`)
	baseURLSuffix     = lazyregexp.New(`((?:/[^/\\]+\.json)?(?:[?#][^\n]*)?)\n?$`)
	httpScheme        = lazyregexp.New(`^[hH][tT][tT][pP][sS]?://`)
	devSuffix         = lazyregexp.New(`~dev\n?$`)
	vendorPrefixQuery = lazyregexp.New(`^\^(([a-zA-Z0-9_.-]+)/[a-zA-Z0-9_.-]*)\*?\n?$`)
)

// NewComposer configures a Composer repository from its repositories entry. Network requests made
// later through the repository use ctx.
func NewComposer(ctx context.Context, repoConfig *phpjson.Array, io transport.IO, config *composerconfig.Config, dl Downloader) (*Composer, error) {
	repoConfig = repoConfig.Clone()
	url := phpjson.ToString(get(repoConfig, "url"))
	if !hasScheme.MatchString(url) {
		if local, ok := fsutil.Realpath(url); ok {
			url = "file://" + local
		} else {
			url = "http://" + url
		}
	}
	url = strings.TrimRight(url, "/")
	if url == "" {
		return nil, errors.New("The repository url must not be an empty string")
	}
	if strings.HasPrefix(url, "https?") {
		url = "https" + url[6:]
	}
	repoConfig.SetString("url", url)
	if bits := phpurl.Parse(strings.ReplaceAll(url, `\`, "/")); bits == nil || bits.Scheme == nil || *bits.Scheme == "" || *bits.Scheme == "0" {
		return nil, errors.New("Invalid url given for Composer repository: " + transport.Sanitize(url))
	}
	options, _ := get(repoConfig, "options").(*phpjson.Array)
	if options == nil {
		options = phpjson.NewArray()
		repoConfig.SetString("options", options)
	}
	r := &Composer{
		ctx: ctx, repoConfig: repoConfig, rawOptions: options, options: transport.OptionsFrom(options),
		url: url, io: io, dl: dl, requirePublishedTime: true,
		freshMetadata: map[string]bool{}, packagesNotFound: map[string]bool{},
	}
	r.owner, r.load = r, r.initialize
	filter, err := parseUserFilter(get(repoConfig, "filter"))
	if err != nil {
		return nil, err
	}
	r.userFilter = filter
	r.allowSSLDowngrade = get(repoConfig, "allow_ssl_downgrade") == true
	r.requirePublishedTime = get(repoConfig, "require-published-time") != false
	if m := packagistOrg.FindStringSubmatch(r.url); m != nil {
		r.url = m[1] + "://repo.packagist.org"
	}
	loc := baseURLSuffix.FindStringSubmatchIndex(r.url)
	r.baseURL = strings.TrimRight(r.url[:loc[2]]+r.url[loc[3]:], "/")

	dir, err := config.Get("cache-repo-dir", 0)
	if err != nil {
		return nil, err
	}
	readOnly, err := config.Get("cache-read-only", 0)
	if err != nil {
		return nil, err
	}
	r.cache = cache.New(io, phpjson.ToString(dir)+"/"+cache.DirName(transport.Sanitize(r.url)), cache.RepoAllowlist, phpjson.Truthy(readOnly))
	return r, nil
}

func get(a *phpjson.Array, key string) any {
	if a == nil {
		return nil
	}
	v, _ := a.GetString(key)
	return v
}

// Name is "composer repo (<url>)".
func (r *Composer) Name() string { return "composer repo (" + transport.Sanitize(r.url) + ")" }

// Config is the repository's configuration, with the url normalized.
func (r *Composer) Config() *phpjson.Array { return r.repoConfig }

// BaseURL is the URL that relative metadata paths and the repository's own dist URLs start with.
func (r *Composer) BaseURL() string { return r.baseURL }

// RequiresPublishedTime is false when require-published-time is turned off for the repository.
func (r *Composer) RequiresPublishedTime() bool { return r.requirePublishedTime }

func (r *Composer) warn(n ui.Notice) { ui.Report(r.io, ui.Normal, n) }

// keyMismatchNotice reports a packages key that names another package than its metadata.
func keyMismatchNotice(composer, key, name, repository string) ui.Notice {
	return ui.Warning(composer, "A repository lists a package under another name",
		ui.Escape("The key '"+key+"' holds metadata for '"+name+"', in "+repository+"."))
}

func (r *Composer) hasProvidersCheck() (bool, error) {
	if _, err := r.loadRootServerFile(nil); err != nil {
		return false, err
	}
	return r.hasProviders, nil
}

// FindPackage returns the first package with the name whose version matches the constraint.
func (r *Composer) FindPackage(name string, constraint version.Constraint) (packages.Interface, error) {
	found, err := r.find(name, constraint, true)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return found[0], nil
}

// FindPackages returns the packages with the name whose versions match the constraint, if any.
func (r *Composer) FindPackages(name string, constraint version.Constraint) ([]packages.Interface, error) {
	return r.find(name, constraint, false)
}

func (r *Composer) find(name string, constraint version.Constraint, first bool) ([]packages.Interface, error) {
	hasProviders, err := r.hasProvidersCheck()
	if err != nil {
		return nil, err
	}
	name = asciiLower(name)
	if r.lazyURL != "" {
		partial, err := r.partialPackages()
		if err != nil {
			return nil, err
		}
		if partial && r.partialByName[name] != nil {
			provided, err := r.whatProvides(name, nil, nil, nil)
			return filterPackages(provided, constraint, first), err
		}
		if r.hasAvailableList && !r.availableContains(name) {
			return nil, nil
		}
		result, err := r.loadAsyncPackages([]Wanted{{Name: name, Constraint: constraint}}, nil, nil, nil, false)
		if err != nil || len(result.Packages) == 0 {
			return nil, err
		}
		if first {
			return result.Packages[:1], nil
		}
		return result.Packages, nil
	}
	if hasProviders {
		names, err := r.providerNames()
		if err != nil {
			return nil, err
		}
		if slices.Contains(names, name) {
			provided, err := r.whatProvides(name, nil, nil, nil)
			return filterPackages(provided, constraint, first), err
		}
		return nil, nil
	}
	return r.Array.FindPackages(name, constraint)
}

func filterPackages(pkgs []packages.Interface, constraint version.Constraint, first bool) []packages.Interface {
	var result []packages.Interface
	for _, pkg := range pkgs {
		if matchesVersion(constraint, pkg.Version()) {
			result = append(result, pkg)
			if first {
				break
			}
		}
	}
	return result
}

// Packages lists every package. Repositories that load metadata per package can list them only when
// they announce their package names or carry them inline.
func (r *Composer) Packages() ([]packages.Interface, error) {
	hasProviders, err := r.hasProvidersCheck()
	if err != nil {
		return nil, err
	}
	if r.lazyURL != "" {
		if r.availablePackages != nil && r.availablePatterns == nil {
			wanted := make([]Wanted, len(r.availableNames))
			for i, name := range r.availableNames {
				wanted[i] = Wanted{Name: name, Constraint: &version.MatchAll{}}
			}
			result, err := r.loadAsyncPackages(wanted, nil, nil, nil, false)
			return result.Packages, err
		}
		partial, err := r.partialPackages()
		if err != nil {
			return nil, err
		}
		if partial {
			var versions []*phpjson.Array
			for _, name := range r.partialNames {
				versions = append(versions, r.partialByName[name]...)
			}
			return r.createPackages(versions, "packages.json inline packages")
		}
		return nil, errors.New("Composer repositories that have lazy providers and no available-packages list can not load the complete list of packages, use getPackageNames instead.")
	}
	if hasProviders {
		return nil, errors.New("Composer repositories that have providers can not load the complete list of packages, use getPackageNames instead.")
	}
	return r.Array.Packages()
}

// HasPackage reports whether a package with the same name and version is in the repository.
func (r *Composer) HasPackage(pkg packages.Interface) (bool, error) {
	pkgs, err := r.Packages()
	if err != nil {
		return false, err
	}
	id := packages.UniqueName(pkg)
	for _, candidate := range pkgs {
		if packages.UniqueName(candidate) == id {
			return true, nil
		}
	}
	return false, nil
}

// AddPackage adds a package and applies the repository's transport options to its own dist URLs.
func (r *Composer) AddPackage(pkg packages.Interface) error {
	if err := r.Array.AddPackage(pkg); err != nil {
		return err
	}
	r.configureTransportOptions(pkg)
	return nil
}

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

func (r *Composer) getJSON(url string) (*phpjson.Array, error) {
	resp, err := r.dl.Get(r.ctx, url, r.options)
	if err != nil {
		return nil, err
	}
	data, err := resp.DecodeJSON()
	if err != nil {
		return nil, err
	}
	r.dl.OutputWarnings(r.url, data)
	return asArray(data), nil
}

func asArray(v any) *phpjson.Array {
	if a, ok := v.(*phpjson.Array); ok {
		return a
	}
	return phpjson.NewArray()
}

func stringList(v any) []string {
	a, _ := v.(*phpjson.Array)
	if a == nil {
		return nil
	}
	var out []string
	for _, value := range a.Values() {
		out = append(out, phpjson.ToString(value))
	}
	return out
}

func (r *Composer) loadPackageList(filter string) ([]string, error) {
	if filter != "" {
		result, err := r.getJSON(r.listURL + "?filter=" + phpurl.URLEncode(filter))
		if err != nil {
			return nil, err
		}
		return stringList(get(result, "packageNames")), nil
	}
	if names, ok := r.cachedList("package-list.txt"); ok {
		return names, nil
	}
	result, err := r.getJSON(r.listURL)
	if err != nil {
		return nil, err
	}
	names := stringList(get(result, "packageNames"))
	if !r.cache.ReadOnly() {
		r.cache.Write("package-list.txt", []byte(strings.Join(names, "\n")))
	}
	return names, nil
}

// LoadPackages loads the wanted packages: from inline data for v1 repositories, from provider files,
// or from per-package metadata files for v2 repositories.
func (r *Composer) LoadPackages(req LoadRequest) (LoadResult, error) {
	hasProviders, err := r.hasProvidersCheck()
	if err != nil {
		return LoadResult{}, err
	}
	partial, err := r.partialPackages()
	if err != nil {
		return LoadResult{}, err
	}
	if !hasProviders && !partial && r.lazyURL == "" {
		return r.Array.LoadPackages(req)
	}
	var result orderedSet
	var namesFound []string
	found := map[string]bool{}
	addFound := func(name string) {
		if !found[name] {
			found[name] = true
			namesFound = append(namesFound, name)
		}
	}
	remaining := req.Names
	if hasProviders || partial {
		remaining = nil
		for _, wanted := range req.Names {
			name := wanted.Name
			if !hasProviders && r.partialByName[name] == nil {
				remaining = append(remaining, wanted)
				continue
			}
			candidates, err := r.whatProvides(name, req.Acceptable, req.Flags, req.AlreadyLoaded)
			if err != nil {
				return LoadResult{}, err
			}
			var matches orderedSet
			for _, candidate := range candidates {
				if candidate.Name() != name {
					return LoadResult{}, errors.New("whatProvides should never return a package with a different name than the requested one")
				}
				addFound(name)
				if matchesVersion(wanted.Constraint, candidate.Version()) {
					matches.add(candidate)
					if alias, ok := candidate.(*packages.Alias); ok {
						matches.add(alias.AliasOf())
					}
				}
			}
			for _, candidate := range candidates {
				if alias, ok := candidate.(*packages.Alias); ok && matches.has(alias.AliasOf()) {
					matches.add(candidate)
				}
			}
			for _, pkg := range matches.list {
				result.add(pkg)
			}
		}
	}
	if r.lazyURL != "" && len(remaining) > 0 {
		if r.hasAvailableList {
			remaining = slices.DeleteFunc(slices.Clone(remaining), func(w Wanted) bool { return !r.availableContains(asciiLower(w.Name)) })
		}
		loaded, err := r.loadAsyncPackages(remaining, req.Acceptable, req.Flags, req.AlreadyLoaded, req.Prefetch)
		if err != nil {
			return LoadResult{}, err
		}
		for _, pkg := range loaded.Packages {
			result.add(pkg)
		}
		for _, name := range loaded.NamesFound {
			addFound(name)
		}
	}
	return LoadResult{NamesFound: namesFound, Packages: result.list}, nil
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
		results, _ := get(search, "results").(*phpjson.Array)
		var out []SearchResult
		if results == nil {
			return out, nil
		}
		for _, value := range results.Values() {
			row := asArray(value)
			if phpjson.Truthy(get(row, "virtual")) {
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
			for _, name := range stringList(get(result, "packageNames")) {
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
	result := SearchResult{Name: phpjson.ToString(get(row, "name")), Raw: row}
	if description, ok := get(row, "description").(string); ok {
		result.Description = &description
	}
	if abandoned := get(row, "abandoned"); abandoned != nil {
		result.Abandoned = abandoned
	}
	return result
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
		providers, _ := get(api, "providers").(*phpjson.Array)
		if providers != nil {
			for _, value := range providers.Values() {
				row := asArray(value)
				provider := Provider{Name: phpjson.ToString(get(row, "name")), Type: phpjson.ToString(get(row, "type"))}
				if description, ok := get(row, "description").(string); ok {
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
				candidateName := phpjson.ToString(get(candidate, "name"))
				provide, _ := get(candidate, "provide").(*phpjson.Array)
				if seen[candidateName] || provide == nil || !provide.Isset(name) {
					continue
				}
				seen[candidateName] = true
				description := ""
				if d := get(candidate, "description"); d != nil {
					description = phpjson.ToString(d)
				}
				result = append(result, Provider{Name: candidateName, Description: &description, Type: phpjson.ToString(get(candidate, "type"))})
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

func (r *Composer) getJSONAllow404(url string) (*phpjson.Array, error) {
	data, err := r.getJSON(url)
	if transport.StatusCode(err) == 404 {
		return nil, nil
	}
	return data, err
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

func (r *Composer) configureTransportOptions(pkg packages.Interface) {
	if r.IsOwnDistURL(pkg) {
		pkg.Data().TransportOptions = r.rawOptions
	}
}

// IsOwnDistURL reports whether the package's dist URL is on this repository. Mirrors never count,
// as lock and installed data may set them.
func (r *Composer) IsOwnDistURL(pkg packages.Interface) bool {
	url := pkg.Data().DistURL
	if url == nil || !strings.HasPrefix(*url, r.baseURL) {
		return false
	}
	rest := (*url)[len(r.baseURL):]
	return rest == "" || rest == "\n" || strings.ContainsRune("/?#", rune(rest[0]))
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
				} else if lastModified, ok := get(cached, "last-modified").(string); ok {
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
		pkgs, _ := get(data, "packages").(*phpjson.Array)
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
		normalizedName := asciiLower(phpjson.ToString(get(v, "name")))
		if normalizedName != name {
			continue
		}
		if !loadingPartial && partial && r.partialByName[normalizedName] != nil {
			continue
		}
		uid := get(v, "uid")
		uidKey := phpjson.ToString(uid)
		if uid != nil && byUID[uidKey] {
			continue
		}
		v, err := withNormalizedVersion(v)
		if err != nil {
			return nil, err
		}
		if alreadyLoaded[name][phpjson.ToString(get(v, "version_normalized"))] {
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

func decodeArray(data []byte) *phpjson.Array {
	v, err := phpjson.Decode(data, true)
	if err != nil {
		return nil
	}
	a, _ := v.(*phpjson.Array)
	return a
}

// withNormalizedVersion fills version_normalized, renormalizing the v1-compatibility default branch alias.
func withNormalizedVersion(v *phpjson.Array) (*phpjson.Array, error) {
	if v.Isset("version_normalized") && get(v, "version_normalized") != version.DefaultBranchAlias {
		return v, nil
	}
	n, err := version.Normalize(phpjson.ToString(get(v, "version")))
	if err != nil {
		return nil, err
	}
	v = v.ShallowClone()
	v.SetString("version_normalized", n)
	return v, nil
}

func (r *Composer) initialize() error {
	data, err := r.loadRootServerFile(nil)
	if err != nil {
		return err
	}
	if data == nil {
		return errors.New("loadRootServerFile should not return true during initialization")
	}
	versions, err := r.loadIncludes(data)
	if err != nil {
		return err
	}
	pkgs, err := r.createPackages(versions, "root file ("+transport.Sanitize(r.packagesJSONURL())+")")
	if err != nil {
		return err
	}
	for _, pkg := range pkgs {
		if err := r.AddPackage(pkg); err != nil {
			return err
		}
	}
	return nil
}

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
		if alreadyLoaded[file.realName][phpjson.ToString(get(normalized, "version_normalized"))] {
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
	if get(data, "minified") == "composer/2.0" {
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
		requires, ok := get(v, "require").(*phpjson.Array)
		if !ok {
			continue
		}
		for _, key := range requires.Keys() {
			name := key.String()
			if packages.IsPlatformPackage(name) || r.hasAvailableList && !r.availableContains(asciiLower(name)) {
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
		name := asciiLower(e.name)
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
	name := asciiLower(fileName)
	url := strings.ReplaceAll(r.lazyURL, "%package%", name)
	cacheKey := "provider-" + strings.ReplaceAll(name, "/", "~") + ".json"
	var cached *phpjson.Array
	lastModified := ""
	if contents, ok := r.cache.Read(cacheKey); ok && len(contents) > 0 && string(contents) != "0" {
		cached = decodeArray(contents)
		lastModified, _ = get(cached, "last-modified").(string)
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
	if data == nil || phpjson.Path(data, "packages", packageName) == nil && get(data, "security-advisories") == nil && get(data, "filter") == nil {
		return nil, source, nil
	}
	return data, source, nil
}

func (r *Composer) isVersionAcceptable(constraint version.Constraint, name string, data *phpjson.Array, acceptable map[string]bool, flags *phpjson.Array) (bool, error) {
	versions := []string{phpjson.ToString(get(data, "version_normalized"))}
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

func (r *Composer) packagesJSONURL() string {
	if bits := phpurl.Parse(strings.ReplaceAll(r.url, `\`, "/")); bits != nil && bits.Path != nil && strings.Contains(*bits.Path, ".json") {
		return r.url
	}
	return r.url + "/packages.json"
}

// loadRootServerFile loads packages.json once, from the cache when it is younger than maxAge seconds
// or unchanged on the server. It returns nil once inline packages consumed the data.
func (r *Composer) loadRootServerFile(maxAge *int) (*phpjson.Array, error) {
	if r.rootLoaded {
		return r.rootData, nil
	}
	var data *phpjson.Array
	if contents, ok := r.cache.Read("packages.json"); ok && len(contents) > 0 && string(contents) != "0" {
		cached := decodeArray(contents)
		if age, ok := r.cache.Age("packages.json"); maxAge != nil && ok && age <= time.Duration(*maxAge)*time.Second {
			data = cached
		} else if lastModified, ok := get(cached, "last-modified").(string); ok {
			fresh, response, err := r.fetchFileIfLastModified(r.packagesJSONURL(), "packages.json", lastModified)
			if err != nil {
				return nil, err
			}
			data = response
			if fresh {
				data = cached
			}
		}
	}
	if data == nil {
		var err error
		if data, err = r.fetchFile(r.packagesJSONURL(), "packages.json", "", true); err != nil {
			return nil, err
		}
	}
	if err := r.readRootData(data); err != nil {
		return nil, err
	}
	r.rootLoaded, r.rootData = true, data
	return data, nil
}

func (r *Composer) readRootData(data *phpjson.Array) error {
	canonical := func(key string) (string, bool, error) {
		value := get(data, key)
		if !phpjson.Truthy(value) {
			return "", false, nil
		}
		url, err := r.canonicalizeURL(phpjson.ToString(value))
		return url, err == nil, err
	}
	for _, key := range []string{"notify-batch", "notify"} {
		url, ok, err := canonical(key)
		if err != nil {
			return err
		}
		if ok {
			r.notifyURL = &url
			break
		}
	}
	if url, ok, err := canonical("search"); err != nil {
		return err
	} else if ok {
		r.searchURL = url
	}
	if mirrors, ok := get(data, "mirrors").(*phpjson.Array); ok && phpjson.Truthy(mirrors) {
		if err := r.readMirrors(mirrors); err != nil {
			return err
		}
	}
	if url, ok, err := canonical("providers-lazy-url"); err != nil {
		return err
	} else if ok {
		r.lazyURL, r.hasProviders = url, true
		r.hasPartialPackages = isNonEmptyArray(get(data, "packages"))
	}
	if url, ok, err := canonical("metadata-url"); err != nil {
		return err
	} else if ok {
		r.lazyURL, r.providersURL, r.hasProviders = url, "", false
		r.hasPartialPackages = isNonEmptyArray(get(data, "packages"))
		r.allowSSLDowngrade = false
		if available := get(data, "available-packages"); phpjson.Truthy(available) {
			r.availablePackages = map[string]bool{}
			r.availableNames = nil
			for _, name := range stringList(available) {
				name = asciiLower(name)
				if !r.availablePackages[name] {
					r.availableNames = append(r.availableNames, name)
				}
				r.availablePackages[name] = true
			}
			r.hasAvailableList = true
		}
		if patterns := get(data, "available-package-patterns"); phpjson.Truthy(patterns) {
			for _, pattern := range stringList(patterns) {
				r.availablePatterns = append(r.availablePatterns, packages.NameToRegexp(pattern))
			}
			r.hasAvailableList = true
		}
		data.DeleteString("providers-url")
		data.DeleteString("providers")
		data.DeleteString("providers-includes")
		if err := r.readPolicyRootData(data); err != nil {
			return err
		}
	}
	if r.allowSSLDowngrade {
		r.url = strings.ReplaceAll(r.url, "https://", "http://")
		r.baseURL = strings.ReplaceAll(r.baseURL, "https://", "http://")
	}
	if url, ok, err := canonical("providers-url"); err != nil {
		return err
	} else if ok {
		r.providersURL, r.hasProviders = url, true
	}
	if url, ok, err := canonical("list"); err != nil {
		return err
	} else if ok {
		r.listURL = url
	}
	if phpjson.Truthy(get(data, "providers")) || phpjson.Truthy(get(data, "providers-includes")) {
		r.hasProviders = true
	}
	if url, ok, err := canonical("providers-api"); err != nil {
		return err
	} else if ok {
		r.providersAPI = url
	}
	return nil
}

func isNonEmptyArray(v any) bool {
	a, ok := v.(*phpjson.Array)
	return ok && a.Len() > 0
}

func (r *Composer) readMirrors(mirrors *phpjson.Array) error {
	mirror := func(url string, preferred bool) *phpjson.Array {
		m := phpjson.NewObject()
		m.SetString("url", url)
		m.SetString("preferred", preferred)
		return m
	}
	for _, value := range mirrors.Values() {
		m := asArray(value)
		preferred := phpjson.Truthy(get(m, "preferred"))
		for _, kind := range []string{"git", "hg"} {
			if url := get(m, kind+"-url"); phpjson.Truthy(url) {
				if r.sourceMirrors == nil {
					r.sourceMirrors = map[string]*phpjson.Array{}
				}
				if r.sourceMirrors[kind] == nil {
					r.sourceMirrors[kind] = phpjson.NewArray()
				}
				r.sourceMirrors[kind].Append(mirror(phpjson.ToString(url), preferred))
			}
		}
		if url := get(m, "dist-url"); phpjson.Truthy(url) {
			canonical, err := r.canonicalizeURL(phpjson.ToString(url))
			if err != nil {
				return err
			}
			if r.distMirrors == nil {
				r.distMirrors = phpjson.NewArray()
			}
			r.distMirrors.Append(mirror(canonical, preferred))
		}
	}
	return nil
}

var urlOrigin = lazyregexp.New(`^[^:]+://[^/]*`)

// canonicalizeURL resolves a root-relative URL against the repository's origin.
func (r *Composer) canonicalizeURL(url string) (string, error) {
	if url == "" {
		return "", errors.New("Expected a string with a value and not an empty string")
	}
	if strings.HasPrefix(url, "/") {
		if origin := urlOrigin.FindString(r.url); origin != "" {
			return origin + url, nil
		}
		return r.url, nil
	}
	return url, nil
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
	pkgs := asArray(get(data, "packages"))
	for _, key := range pkgs.Keys() {
		versions, _ := pkgs.Get(key)
		list, _ := versions.(*phpjson.Array)
		if list == nil {
			continue
		}
		for _, value := range list.Values() {
			v := asArray(value)
			name := asciiLower(phpjson.ToString(get(v, "name")))
			if r.partialByName[name] == nil {
				r.partialNames = append(r.partialNames, name)
			}
			r.partialByName[name] = append(r.partialByName[name], v)
			if !r.warnedPackageIndex && name != asciiLower(key.String()) {
				r.warn(keyMismatchNotice(fmt.Sprintf("<warning>Warning: the packages key '%s' doesn't match the name defined in the package metadata '%s' in repository %s</warning>", key.String(), phpjson.ToString(get(v, "name")), r.baseURL),
					key.String(), phpjson.ToString(get(v, "name")), r.baseURL))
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
	if providers, ok := get(data, "providers").(*phpjson.Array); ok {
		if r.providerListing == nil {
			r.providerListing = phpjson.NewObject()
		}
		r.providerListing = phpjson.Merge(r.providerListing, providers)
	}
	includes, _ := get(data, "provider-includes").(*phpjson.Array)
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
	if pkgs, ok := get(data, "packages").(*phpjson.Array); ok {
		for _, key := range pkgs.Keys() {
			list, _ := pkgs.Get(key)
			entries, _ := list.(*phpjson.Array)
			if entries == nil {
				continue
			}
			for _, value := range entries.Values() {
				v := asArray(value)
				versions = append(versions, v)
				name := phpjson.ToString(get(v, "name"))
				if !r.warnedPackageIndex && asciiLower(key.String()) != asciiLower(name) {
					r.warnedPackageIndex = true
					r.warn(keyMismatchNotice(fmt.Sprintf("<warning>Warning: the packages key '%s' doesn't match the name defined in the package metadata '%s' in repository %s</warning>", key.String(), name, r.baseURL),
						key.String(), name, r.baseURL))
				}
			}
		}
	}
	if includes, ok := get(data, "includes").(*phpjson.Array); ok {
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

func (r *Composer) createPackages(versions []*phpjson.Array, source string) ([]packages.Interface, error) {
	if len(versions) == 0 {
		return nil, nil
	}
	prepared := make([]*phpjson.Array, len(versions))
	for i, v := range versions {
		if !v.Isset("notification-url") {
			v = v.ShallowClone()
			r.setNotificationURL(v)
		}
		prepared[i] = v
	}
	return r.packagesFrom(prepared, source)
}

// setNotificationURL gives version data the repository's notification URL, or none.
func (r *Composer) setNotificationURL(v *phpjson.Array) {
	if r.notifyURL != nil {
		v.SetString("notification-url", *r.notifyURL)
	} else {
		v.SetString("notification-url", nil)
	}
}

// packagesFrom turns version data that already has its notification URL into packages of r.
func (r *Composer) packagesFrom(prepared []*phpjson.Array, source string) ([]packages.Interface, error) {
	pkgs, err := r.loader.LoadPackages(prepared)
	if err != nil {
		from := ""
		if source != "" {
			from = " from " + source
		}
		return nil, fmt.Errorf("Could not load packages in %s%s: [UnexpectedValueException] %w", r.Name(), from, err)
	}
	for _, pkg := range pkgs {
		data := pkg.Data()
		if data.SourceType != nil && r.sourceMirrors[*data.SourceType] != nil {
			data.SourceMirrors = r.sourceMirrors[*data.SourceType]
		}
		if r.distMirrors != nil {
			data.DistMirrors = r.distMirrors
		} else {
			data.DistMirrors = nil
		}
		r.configureTransportOptions(pkg)
	}
	return pkgs, nil
}

// fetchFile downloads a metadata file, checks its hash when one is known, and caches it. When the
// download fails, a cached copy is used and the repository is marked as out of date.
func (r *Composer) fetchFile(filename, cacheKey, hash string, storeLastModified bool) (*phpjson.Array, error) {
	if filename == "" {
		return nil, errors.New("$filename should not be an empty string")
	}
	if pos := strings.IndexByte(filename, '$'); pos > 0 && httpScheme.MatchString(filename) {
		filename = filename[:pos] + "%24" + filename[pos+1:]
	}
	for retries := 3; retries > 0; retries-- {
		// A plugin's URL carries over to the retries, as Composer reassigns $filename.
		var opts transport.Options
		var err error
		if filename, opts, err = r.preFileDownload(filename, r.options); err != nil {
			return nil, err
		}
		resp, err := r.dl.Get(r.ctx, filename, opts)
		if err == nil && hash != "" {
			sum := sha256.Sum256(resp.Body)
			if hex.EncodeToString(sum[:]) != hash {
				if r.allowSSLDowngrade {
					r.url = strings.ReplaceAll(r.url, "http://", "https://")
					r.baseURL = strings.ReplaceAll(r.baseURL, "http://", "https://")
					filename = strings.ReplaceAll(filename, "http://", "https://")
				}
				if retries > 1 {
					sleep(r.ctx, 100*time.Millisecond)
					continue
				}
				return nil, &SecurityError{Message: "The contents of " + transport.Sanitize(filename) + " do not match its signature. This could indicate a man-in-the-middle attack or e.g. antivirus software corrupting files. Try running composer again and report this if you think it is a mistake."}
			}
		}
		var checksum *string
		if hash != "" {
			checksum = &hash
		}
		if err == nil {
			err = r.postFileDownload(filename, checksum, resp)
		}
		var data any
		if err == nil {
			data, err = resp.DecodeJSON()
		}
		if err == nil {
			r.dl.OutputWarnings(r.url, data)
			result := asArray(data)
			if cacheKey != "" && !r.cache.ReadOnly() {
				body := string(resp.Body)
				if storeLastModified {
					if lastModified, ok := resp.Header("last-modified"); ok {
						result.SetString("last-modified", lastModified)
						body = phpjson.MustEncode(result, 0)
					}
				}
				r.cache.Write(cacheKey, []byte(body))
			}
			return result, nil
		}
		if transport.StatusCode(err) == 404 || isSecurityError(err) {
			return nil, err
		}
		if cacheKey != "" {
			if contents, ok := r.cache.Read(cacheKey); ok && len(contents) > 0 && string(contents) != "0" {
				r.markDegraded(err)
				parsed, perr := jsonfile.ParseJSON(string(contents), filepath.ToSlash(r.cache.Root()+cacheKey))
				if perr != nil {
					return nil, perr
				}
				return asArray(parsed), nil
			}
		}
		return nil, err
	}
	return nil, errors.New("ComposerRepository: Undefined $data. Please report at https://github.com/composer/composer/issues/new.")
}

func isSecurityError(err error) bool {
	var repo *SecurityError
	var tls *transport.SecurityError
	return errors.As(err, &repo) || errors.As(err, &tls)
}

func (r *Composer) markDegraded(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.degradedMode {
		r.warn(ui.Warning("<warning>"+transport.Sanitize(r.url)+" could not be fully loaded ("+err.Error()+"), package information was loaded from the local cache and may be out of date</warning>",
			ui.Escape(transport.Sanitize(r.url)+" didn't fully load"), "Pico used cached package data, which may be out of date.", ui.Escape(err.Error())))
	}
	r.degradedMode = true
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// fetchFileIfLastModified asks for a file only if it changed since the cached copy. It reports fresh
// when the cached copy is still current, including when the request fails.
func (r *Composer) fetchFileIfLastModified(filename, cacheKey, lastModified string) (bool, *phpjson.Array, error) {
	if filename == "" {
		return false, nil, errors.New("$filename should not be an empty string")
	}
	filename, opts, err := r.preFileDownload(filename, r.options)
	if err != nil {
		return false, nil, err
	}
	resp, err := r.dl.Get(r.ctx, filename, opts.WithHeader("If-Modified-Since: "+lastModified))
	if err == nil && len(resp.Body) == 0 && resp.StatusCode == 304 {
		return true, nil, nil
	}
	if err == nil {
		err = r.postFileDownload(filename, nil, resp)
	}
	var data any
	if err == nil {
		data, err = resp.DecodeJSON()
	}
	if err != nil {
		if transport.StatusCode(err) == 404 || isSecurityError(err) {
			return false, nil, err
		}
		r.markDegraded(err)
		return true, nil, nil
	}
	r.dl.OutputWarnings(r.url, data)
	result := asArray(data)
	body := string(resp.Body)
	if modified, ok := resp.Header("last-modified"); ok {
		result.SetString("last-modified", modified)
		body = phpjson.MustEncode(result, 0)
	}
	if !r.cache.ReadOnly() {
		r.cache.Write(cacheKey, []byte(body))
	}
	return false, result, nil
}

type fetchResult struct {
	fresh bool
	data  *phpjson.Array
}

// asyncFetchFile fetches a v2 metadata file. A 404 counts as a package the repository does not have,
// and is remembered for the rest of the run.
func (r *Composer) asyncFetchFile(filename, cacheKey, lastModified string) (fetchResult, error) {
	if filename == "" {
		return fetchResult{}, errors.New("$filename should not be an empty string")
	}
	r.mu.Lock()
	notFound, fresh := r.packagesNotFound[filename], r.freshMetadata[filename]
	r.mu.Unlock()
	if notFound {
		return fetchResult{data: phpjson.Pair("packages", phpjson.NewArray())}, nil
	}
	if fresh && lastModified != "" {
		return fetchResult{fresh: true}, nil
	}
	filename, opts, err := r.preFileDownload(filename, r.options)
	if err != nil {
		return fetchResult{}, err
	}
	if lastModified != "" {
		opts = opts.WithHeader("If-Modified-Since: " + lastModified)
	}
	resp, err := r.dl.Get(r.ctx, filename, opts)
	if err == nil {
		return r.acceptMetadata(filename, cacheKey, resp)
	}
	if transport.StatusCode(err) == 404 {
		r.remember(r.packagesNotFound, filename)
		return fetchResult{}, nil
	}
	r.markDegraded(err)
	if lastModified != "" {
		return r.acceptMetadata(filename, cacheKey, &transport.Response{URL: r.url, StatusCode: 304})
	}
	if transport.StatusCode(err) == 499 {
		return r.acceptMetadata(filename, cacheKey, &transport.Response{URL: r.url, StatusCode: 404})
	}
	return fetchResult{}, err
}

func (r *Composer) remember(set map[string]bool, filename string) {
	r.mu.Lock()
	set[filename] = true
	r.mu.Unlock()
}

func (r *Composer) acceptMetadata(filename, cacheKey string, resp *transport.Response) (fetchResult, error) {
	if resp.StatusCode == 404 {
		r.remember(r.packagesNotFound, filename)
		return fetchResult{data: phpjson.Pair("packages", phpjson.NewArray())}, nil
	}
	if len(resp.Body) == 0 && resp.StatusCode == 304 {
		r.remember(r.freshMetadata, filename)
		return fetchResult{fresh: true}, nil
	}
	decoded, err := resp.DecodeJSON()
	if err != nil {
		return fetchResult{}, err
	}
	r.dl.OutputWarnings(r.url, decoded)
	data := asArray(decoded)
	body := string(resp.Body)
	if modified, ok := resp.Header("last-modified"); ok {
		data.SetString("last-modified", modified)
		body = phpjson.MustEncode(data, phpjson.UnescapedSlashes|phpjson.UnescapedUnicode)
	}
	if !r.cache.ReadOnly() {
		r.cache.Write(cacheKey, []byte(body))
	}
	r.remember(r.freshMetadata, filename)
	return fetchResult{data: data}, nil
}

// preFileDownload lets plugins change a metadata URL and its transport options before the request.
func (r *Composer) preFileDownload(filename string, opts transport.Options) (string, transport.Options, error) {
	events := r.fileEvents()
	if events == nil {
		return filename, opts, nil
	}
	url, options, err := events.PreFileDownload(r, filename)
	if err != nil || options == nil {
		return url, opts, err
	}
	return url, transport.OptionsFrom(options), nil
}

// postFileDownload shows plugins a metadata response before Pico decodes it.
func (r *Composer) postFileDownload(filename string, checksum *string, resp *transport.Response) error {
	events := r.fileEvents()
	if events == nil {
		return nil
	}
	return events.PostFileDownload(r, filename, checksum, resp)
}

func (r *Composer) fileEvents() FileEvents {
	if r.events == nil {
		return nil
	}
	return r.events()
}

// RawOptions are the repository's transport options as configured.
func (r *Composer) RawOptions() *phpjson.Array { return r.rawOptions }

// URL is the url of the repository's configuration, which the host finds its own copy by.
func (r *Composer) URL() string {
	url, _ := get(r.repoConfig, "url").(string)
	return url
}

// PackagesJSONURL is the URL of the repository's packages.json.
func (r *Composer) PackagesJSONURL() string { return r.packagesJSONURL() }
