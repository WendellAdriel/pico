package repository

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/WendellAdriel/pico/internal/advisory"
	"github.com/WendellAdriel/pico/internal/filterlist"

	"github.com/WendellAdriel/pico/internal/cache"
	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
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
	url := phpjson.ToString(repoConfig.Value("url"))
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
	options, _ := repoConfig.Value("options").(*phpjson.Array)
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
	filter, err := parseUserFilter(repoConfig.Value("filter"))
	if err != nil {
		return nil, err
	}
	r.userFilter = filter
	r.allowSSLDowngrade = repoConfig.Value("allow_ssl_downgrade") == true
	r.requirePublishedTime = repoConfig.Value("require-published-time") != false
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
	name = phpjson.Lower(name)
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
			remaining = slices.DeleteFunc(slices.Clone(remaining), func(w Wanted) bool { return !r.availableContains(phpjson.Lower(w.Name)) })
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
	if v.Isset("version_normalized") && v.Value("version_normalized") != version.DefaultBranchAlias {
		return v, nil
	}
	n, err := version.Normalize(phpjson.ToString(v.Value("version")))
	if err != nil {
		return nil, err
	}
	v = v.ShallowClone()
	v.SetString("version_normalized", n)
	return v, nil
}

func isNonEmptyArray(v any) bool {
	a, ok := v.(*phpjson.Array)
	return ok && a.Len() > 0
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

// RawOptions are the repository's transport options as configured.
func (r *Composer) RawOptions() *phpjson.Array { return r.rawOptions }

// URL is the url of the repository's configuration, which the host finds its own copy by.
func (r *Composer) URL() string {
	url, _ := r.repoConfig.Value("url").(string)
	return url
}

// PackagesJSONURL is the URL of the repository's packages.json.
func (r *Composer) PackagesJSONURL() string { return r.packagesJSONURL() }
