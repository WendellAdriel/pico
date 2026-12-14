package repository

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/WendellAdriel/pico/internal/advisory"
	"github.com/WendellAdriel/pico/internal/filterlist"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// advisoryAPIBatchSize is how many names one security-advisories API request asks about.
const advisoryAPIBatchSize = 500

// metadataWorkers bounds the metadata files read at once for advisories and filters.
const metadataWorkers = 16

// advisoryConfig is the root file's security-advisories key.
type advisoryConfig struct {
	metadata bool
	apiURL   string
}

// userFilter is the repository config's filter key: false turns filtering off, an object skips lists.
type userFilter struct {
	disabled bool
	skipped  map[string]bool
}

// parseUserFilter is parseUserFilterConfig.
func parseUserFilter(raw any) (userFilter, error) {
	switch raw {
	case false:
		return userFilter{disabled: true}, nil
	case nil, true:
		return userFilter{}, nil
	}
	config, ok := raw.(*phpjson.Array)
	if !ok {
		return userFilter{}, errors.New(`Repository "filter" must be a boolean or an object mapping advertised list names to false.`)
	}
	parsed := userFilter{skipped: map[string]bool{}}
	for i, key := range config.Keys() {
		if key.IsInt() || key.String() == "" {
			return userFilter{}, errors.New(`Repository "filter" keys must be non-empty list-name strings.`)
		}
		switch value := config.Values()[i]; value {
		case true:
		case false:
			parsed.skipped[key.String()] = true
		default:
			return userFilter{}, fmt.Errorf(`Repository "filter" entry for "%s" must be a boolean; got %s.`, key.String(), phpjson.VarExport(value, ""))
		}
	}
	return parsed, nil
}

// readPolicyRootData reads the security-advisories and filter keys of a metadata-url root file.
func (r *Composer) readPolicyRootData(data *phpjson.Array) error {
	if config, ok := data.Value("security-advisories").(*phpjson.Array); ok {
		r.advisories = &advisoryConfig{metadata: phpjson.Truthy(config.Value("metadata"))}
		if apiURL, ok := config.Value("api-url").(string); ok {
			canonical, err := r.canonicalizeURL(apiURL)
			if err != nil {
				return err
			}
			r.advisories.apiURL = canonical
		}
		if r.advisories.apiURL == "" && !r.hasAvailableList {
			return errors.New("Invalid security advisory configuration on " + r.Name() + ": If the repository does not provide a security-advisories.api-url then available-packages or available-package-patterns are required to be provided for performance reason.")
		}
	}
	if config, ok := data.Value("filter").(*phpjson.Array); ok {
		info, err := filterlist.ReadRepositoryInfo(config, r.canonicalizeURL)
		if err != nil {
			return err
		}
		r.filter = &info
	}
	return nil
}

var rootMaxAge = 600

// HasSecurityAdvisories reports whether the root file advertises advisories.
func (r *Composer) HasSecurityAdvisories() (bool, error) {
	if _, err := r.loadRootServerFile(&rootMaxAge); err != nil {
		return false, err
	}
	return r.advisories != nil && (r.advisories.metadata || r.advisories.apiURL != ""), nil
}

// SecurityAdvisories reads the advisories from the package metadata when partial ones do, and asks the
// API about the rest.
func (r *Composer) SecurityAdvisories(wanted *advisory.Wanted, allowPartial bool) (advisory.ByPackage, error) {
	if _, err := r.loadRootServerFile(&rootMaxAge); err != nil {
		return nil, err
	}
	if r.advisories == nil {
		return nil, nil
	}
	wanted = r.availableOnly(wanted)
	found := map[string][]*advisory.Advisory{}
	var order []string
	add := func(name string, list []*advisory.Advisory) {
		if _, ok := found[name]; !ok {
			order = append(order, name)
		}
		found[name] = list
	}
	matching := func(name string, constraint version.Constraint, list []*advisory.Advisory) []*advisory.Advisory {
		var kept []*advisory.Advisory
		for _, a := range list {
			if a.Affected.Matches(constraint) {
				kept = append(kept, a)
			}
		}
		return kept
	}

	if r.advisories.metadata && (allowPartial || r.advisories.apiURL == "") {
		var names []string
		for _, name := range wanted.Names() {
			if lower := phpjson.Lower(name); !packages.IsPlatformPackage(lower) && lower != "__root__" {
				names = append(names, lower)
			}
		}
		results, err := r.metadataFor(names)
		if err != nil {
			return nil, err
		}
		var answered []string
		for i, name := range names {
			list, ok := results[i].(*phpjson.Array)
			if !ok {
				continue
			}
			answered = append(answered, name)
			constraint, _ := wanted.Get(name)
			var created []*advisory.Advisory
			for _, value := range list.Values() {
				if data, ok := value.(*phpjson.Array); ok {
					created = append(created, advisory.Create(name, data))
				}
			}
			if kept := matching(name, constraint, created); len(kept) > 0 {
				add(name, kept)
			}
		}
		wanted = wanted.Without(func(name string) bool { return slices.Contains(answered, name) })
	}

	if r.advisories.apiURL != "" {
		byName := advisory.NewWanted()
		for _, name := range wanted.Names() {
			constraint, _ := wanted.Get(name)
			byName.Set(phpjson.Lower(name), constraint)
		}
		if err := r.queryAdvisoryAPI(byName); err != nil {
			return nil, err
		}
		for _, name := range byName.Names() {
			list := r.advisoryAPIResults[name]
			if list == nil {
				continue
			}
			constraint, _ := byName.Get(name)
			if kept := matching(name, constraint, list); len(kept) > 0 {
				add(name, kept)
			}
		}
	}
	var result advisory.ByPackage
	for _, name := range order {
		result = result.Add(name, found[name]...)
	}
	return result, nil
}

// queryAdvisoryAPI asks the security-advisories API about the names it was not asked about yet. A name
// the API leaves out is remembered with an empty list.
func (r *Composer) queryAdvisoryAPI(wanted *advisory.Wanted) error {
	var query []string
	for _, name := range wanted.Names() {
		if _, ok := r.advisoryAPIResults[name]; !ok {
			query = append(query, name)
		}
	}
	if len(query) == 0 {
		return nil
	}
	if r.advisoryAPIResults == nil {
		r.advisoryAPIResults = map[string][]*advisory.Advisory{}
	}
	var batches [][]string
	for batch := range slices.Chunk(query, advisoryAPIBatchSize) {
		batches = append(batches, batch)
	}
	responses := make([]*phpjson.Array, len(batches))
	errs := make([]error, len(batches))
	var wg sync.WaitGroup
	for i, batch := range batches {
		wg.Go(func() {
			opts := r.options.WithHeader("Content-type: application/x-www-form-urlencoded")
			// A read-only query, so transient failures are retried (e42259585).
			opts.Method, opts.Body, opts.Timeout, opts.Idempotent = "POST", []byte(packagesQuery(batch)), transport.APITimeout, true
			resp, err := r.dl.Get(r.ctx, r.advisories.apiURL, opts)
			if err != nil {
				errs[i] = err
				return
			}
			decoded, err := resp.DecodeJSON()
			if err != nil {
				errs[i] = err
				return
			}
			responses[i] = asArray(decoded)
		})
	}
	wg.Wait()
	if err := firstError(errs); err != nil {
		return err
	}
	warned := false
	for i, data := range responses {
		if i == 0 {
			r.dl.OutputWarnings(r.url, data)
		}
		advisories, _ := data.Value("advisories").(*phpjson.Array)
		if advisories == nil {
			continue
		}
		for j, key := range advisories.Keys() {
			name := phpjson.Lower(key.String())
			if !slices.Contains(query, name) {
				// A name served from the earlier results was asked for, so it is not unexpected.
				if _, asked := wanted.Get(name); !warned && !asked {
					requested := strings.Join(query, ", ")
					if len(query) > 20 {
						requested = strings.Join(query[:20], ", ") + " and " + strconv.Itoa(len(query)-20) + " more"
					}
					r.warn(ui.Warning("<warning>"+r.Name()+" returned names which were not requested in response to the security-advisories API. "+name+" was not requested but is present in the response. Requested names were: "+requested+"</warning>",
						"Unexpected advisory results", r.Name()+" sent advisories for "+name+", which Pico didn't ask about. Pico ignored them."))
					warned = true
				}
				continue
			}
			list := []*advisory.Advisory{}
			if entries, ok := advisories.Values()[j].(*phpjson.Array); ok {
				for _, value := range entries.Values() {
					if entry, ok := value.(*phpjson.Array); ok {
						list = append(list, advisory.Create(name, entry))
					}
				}
			}
			r.advisoryAPIResults[name] = list
		}
	}
	for _, name := range query {
		if _, ok := r.advisoryAPIResults[name]; !ok {
			r.advisoryAPIResults[name] = nil
		}
	}
	return nil
}

func firstError(errs []error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// packagesQuery is http_build_query(['packages' => $names]).
func packagesQuery(names []string) string {
	parts := make([]string, len(names))
	for i, name := range names {
		parts[i] = url.QueryEscape("packages["+strconv.Itoa(i)+"]") + "=" + url.QueryEscape(name)
	}
	return strings.Join(parts, "&")
}

// availableOnly drops the names the repository's available-packages lists leave out.
func (r *Composer) availableOnly(wanted *advisory.Wanted) *advisory.Wanted {
	if !r.hasAvailableList {
		return wanted
	}
	return wanted.Without(func(name string) bool { return !r.availableContains(phpjson.Lower(name)) })
}

// metadataFor reads the security-advisories key of each name's metadata file, at most metadataWorkers at
// once. A name without the key gets nil.
func (r *Composer) metadataFor(names []string) ([]any, error) {
	return r.metadataKey(names, "security-advisories")
}

func (r *Composer) metadataKey(names []string, key string) ([]any, error) {
	results := make([]any, len(names))
	errs := make([]error, len(names))
	slots := make(chan struct{}, metadataWorkers)
	var wg sync.WaitGroup
	for i, name := range names {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			data, _, err := r.startCachedAsyncDownload(name, name)
			if err != nil {
				errs[i] = err
				return
			}
			if value, ok := data.Value(key).(*phpjson.Array); ok {
				results[i] = value
			}
		})
	}
	wg.Wait()
	if err := firstError(errs); err != nil {
		return nil, err
	}
	return results, nil
}

// HasFilter reports whether the root file advertises filter lists in the package metadata.
func (r *Composer) HasFilter() (bool, error) {
	if r.userFilter.disabled {
		return false, nil
	}
	if _, err := r.loadRootServerFile(&rootMaxAge); err != nil {
		return false, err
	}
	return r.filter != nil && r.filter.Metadata, nil
}

// FilterLists names the advertised lists the repository config does not skip.
func (r *Composer) FilterLists() ([]string, error) {
	if r.userFilter.disabled {
		return nil, nil
	}
	if _, err := r.loadRootServerFile(&rootMaxAge); err != nil {
		return nil, err
	}
	if r.filter == nil {
		return nil, nil
	}
	var lists []string
	for _, name := range r.filter.Lists {
		if !r.userFilter.skipped[name] {
			lists = append(lists, name)
		}
	}
	return lists, nil
}

// Filter asks the filter API when there is one and no metadata was fetched this run; otherwise it reads
// the package metadata, first narrowed by the summary when there is one.
func (r *Composer) Filter(wanted *advisory.Wanted, lists []string) (filterlist.ByList, error) {
	if _, err := r.loadRootServerFile(&rootMaxAge); err != nil {
		return nil, err
	}
	wanted = r.availableOnly(wanted)
	r.mu.Lock()
	fetchedMetadata := len(r.freshMetadata) > 0
	r.mu.Unlock()
	if r.filter != nil && r.filter.APIURL != "" && !fetchedMetadata {
		data, err := filterlist.PostPurls(r.ctx, r.dl, r.filter.APIURL, r.options, wanted, lists)
		if err != nil {
			return nil, err
		}
		r.dl.OutputWarnings(r.url, data)
		entries, ok := data.Value("filter").(*phpjson.Array)
		if !ok {
			return nil, &transport.TransportError{Message: "Filter api-url " + r.filter.APIURL + " returned an unexpected response for " + r.Name()}
		}
		return filterlist.Build(entries, wanted, "")
	}
	// With metadata fetched this run, the files below come from the cache, so the summary is skipped.
	if r.filter != nil && r.filter.SummaryURL != "" && !fetchedMetadata {
		summary, err := r.loadFilterSummary()
		if err != nil {
			return nil, err
		}
		candidates := map[string]bool{}
		for _, list := range lists {
			for _, entry := range summary[list] {
				constraint, ok := wanted.Get(entry[0])
				if !ok {
					continue
				}
				if _, all := constraint.(*version.MatchAll); !all {
					parsed, err := version.ParseConstraints(entry[1])
					if err != nil {
						return nil, err
					}
					if !parsed.Matches(constraint) {
						continue
					}
				}
				candidates[entry[0]] = true
			}
		}
		wanted = wanted.Without(func(name string) bool { return !candidates[name] })
	}
	var names []string
	for _, name := range wanted.Names() {
		if lower := phpjson.Lower(name); !packages.IsPlatformPackage(lower) && lower != "__root__" {
			names = append(names, lower)
		}
	}
	results, err := r.metadataKey(names, "filter")
	if err != nil {
		return nil, err
	}
	var filter filterlist.ByList
	for i, name := range names {
		data, ok := results[i].(*phpjson.Array)
		if !ok {
			continue
		}
		built, err := filterlist.Build(data, wanted, name)
		if err != nil {
			return nil, err
		}
		for _, list := range built {
			filter = filter.Add(list.Name, list.Entries...)
		}
	}
	return filter, nil
}

// loadFilterSummary reads the summary: by list name, each package name and its constraint.
func (r *Composer) loadFilterSummary() (map[string][][2]string, error) {
	const cacheKey = "filter-summary.json"
	var cached *phpjson.Array
	lastModified := ""
	if contents, ok := r.cache.Read(cacheKey); ok {
		if decoded, err := phpjson.Decode(contents, true); err == nil {
			if cached, _ = decoded.(*phpjson.Array); cached != nil {
				lastModified, _ = cached.Value("last-modified").(string)
			}
		}
	}
	f, err := r.asyncFetchFile(r.filter.SummaryURL, cacheKey, lastModified)
	if err != nil {
		return nil, err
	}
	data := f.data
	if f.fresh {
		data = cached
	}
	lists, ok := data.Value("filter").(*phpjson.Array)
	if !ok {
		return nil, &transport.TransportError{Message: "Filter summary URL " + r.filter.SummaryURL + " returned 404 for " + r.Name(), StatusCode: 404}
	}
	summary := map[string][][2]string{}
	for i, key := range lists.Keys() {
		entries, ok := lists.Values()[i].(*phpjson.Array)
		if key.IsInt() || !ok {
			name := ""
			if !key.IsInt() {
				name = key.String()
			}
			return nil, errors.New("Invalid filter summary received from " + r.Name() + `: list "` + name + `" must map to an object of package => constraint`)
		}
		for j, packageKey := range entries.Keys() {
			constraint, ok := entries.Values()[j].(string)
			if packageKey.IsInt() || !ok {
				return nil, errors.New("Invalid filter summary received from " + r.Name() + `: list "` + key.String() + `" entries must be strings`)
			}
			summary[key.String()] = append(summary[key.String()], [2]string{phpjson.Lower(packageKey.String()), constraint})
		}
	}
	return summary, nil
}
