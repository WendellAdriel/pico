// Package filterlist ports Composer's filter lists (Composer\FilterList): entries such as malware reports
// that repositories and URL sources publish, and their matching against packages.
package filterlist

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/advisory"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/policy"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/version"
)

// Entry is FilterListEntry.
type Entry struct {
	PackageName string
	List        string
	Constraint  version.Constraint
	URL         *string
	Reason      *string
	ID          *string
	Source      *string
}

// Create is FilterListEntry::create.
func Create(list string, data *phpjson.Array) (*Entry, error) {
	constraintValue, _ := data.GetString("constraint")
	constraint, err := version.ParseConstraints(phpjson.ToString(constraintValue))
	if err != nil {
		return nil, err
	}
	name, _ := data.GetString("package")
	optional := func(key string) *string {
		value, _ := data.GetString(key)
		if value == nil {
			return nil
		}
		s := phpjson.ToString(value)
		return &s
	}
	return &Entry{phpjson.ToString(name), list, constraint, optional("url"), optional("reason"), optional("id"), optional("source")}, nil
}

// ByList holds entries by list name, in order.
type ByList []List

// List is one list's entries.
type List struct {
	Name    string
	Entries []*Entry
}

// Add appends entries to a list.
func (b ByList) Add(name string, entries ...*Entry) ByList {
	if i := slices.IndexFunc(b, func(l List) bool { return l.Name == name }); i >= 0 {
		b[i].Entries = append(b[i].Entries, entries...)
		return b
	}
	return append(b, List{name, entries})
}

// Provider is FilterListProviderInterface.
type Provider interface {
	HasFilter() (bool, error)
	Filter(wanted *advisory.Wanted, lists []string) (ByList, error)
	FilterLists() ([]string, error)
}

// Build is FilterListEntryBuilder::build: the entries of raw (list name to entries) for wanted packages
// at matching versions. defaultPackage names entries without a package, or skips them when empty.
func Build(raw *phpjson.Array, wanted *advisory.Wanted, defaultPackage string) (ByList, error) {
	var result ByList
	for i, key := range raw.Keys() {
		entries, ok := raw.Values()[i].(*phpjson.Array)
		if key.IsInt() || !ok {
			continue
		}
		for _, value := range entries.Values() {
			data, ok := value.(*phpjson.Array)
			if !ok || !data.Isset("constraint") {
				continue
			}
			if !data.Isset("package") {
				if defaultPackage == "" {
					continue
				}
				data = data.Clone()
				data.SetString("package", defaultPackage)
			}
			entry, err := Create(key.String(), data)
			if err != nil {
				return nil, err
			}
			constraint, ok := wanted.Get(entry.PackageName)
			if !ok || !entry.Constraint.Matches(constraint) {
				continue
			}
			result = result.Add(key.String(), entry)
		}
	}
	return result, nil
}

// RepositoryInfo is ComposerRepositoryFilterInformation: the filter key of a repository's root file.
type RepositoryInfo struct {
	Metadata   bool
	Lists      []string
	SummaryURL string
	APIURL     string
}

// ReadRepositoryInfo is ComposerRepositoryFilterInformation::fromData. Lists using a built-in or reserved
// name are dropped.
func ReadRepositoryInfo(data *phpjson.Array, canonicalize func(string) (string, error)) (RepositoryInfo, error) {
	var info RepositoryInfo
	if lists, ok := get(data, "lists").(*phpjson.Array); ok {
		for i, key := range lists.Keys() {
			config, ok := lists.Values()[i].(*phpjson.Array)
			if key.IsInt() || !ok || !phpjson.Truthy(get(config, "enabled")) {
				continue
			}
			name := key.String()
			if slices.Contains([]string{policy.Advisories, policy.Abandoned, policy.Cooldown}, name) || policy.FutureReservedListNameError(name) != "" {
				continue
			}
			info.Lists = append(info.Lists, name)
		}
	}
	for key, target := range map[string]*string{"summary-url": &info.SummaryURL, "api-url": &info.APIURL} {
		if url, ok := get(data, key).(string); ok && url != "" {
			canonical, err := canonicalize(url)
			if err != nil {
				return info, err
			}
			*target = canonical
		}
	}
	info.Metadata = phpjson.Truthy(get(data, "metadata"))
	return info, nil
}

func get(a *phpjson.Array, key string) any {
	if a == nil {
		return nil
	}
	v, _ := a.GetString(key)
	return v
}

// Downloader sends the filter API's POST requests.
type Downloader interface {
	Get(ctx context.Context, url string, opts transport.Options) (*transport.Response, error)
}

// PostPurls is FilterListApiClient::postPurls: the wanted packages as purls and the lists, as JSON.
func PostPurls(ctx context.Context, dl Downloader, url string, options transport.Options, wanted *advisory.Wanted, lists []string) (*phpjson.Array, error) {
	var purls, listNames []any
	for _, name := range wanted.Names() {
		purls = append(purls, "pkg://composer/"+name)
	}
	for _, list := range lists {
		listNames = append(listNames, list)
	}
	body, err := phpjson.Encode(phpjson.Merge(phpjson.Pair("packages", phpjson.List(purls...)), phpjson.Pair("lists", phpjson.List(listNames...))), 0)
	if err != nil {
		return nil, err
	}
	options.Method = "POST"
	options.Headers = append(slices.Clone(options.Headers), "Content-type: application/json")
	options.Body = []byte(body)
	options.Timeout = transport.APITimeout
	response, err := dl.Get(ctx, url, options)
	if err != nil {
		return nil, err
	}
	decoded, err := phpjson.Decode(response.Body, true)
	if err != nil {
		return nil, &transport.TransportError{Message: `"` + url + `" does not contain valid JSON` + "\n" + err.Error()}
	}
	data, _ := decoded.(*phpjson.Array)
	if data == nil {
		data = phpjson.NewArray()
	}
	return data, nil
}

// URLSourceProvider is UrlSourceFilterListProvider: one custom list served from a URL.
type URLSourceProvider struct {
	ctx    context.Context
	dl     Downloader
	source policy.URLSource
}

func (p *URLSourceProvider) HasFilter() (bool, error) { return true, nil }

func (p *URLSourceProvider) FilterLists() ([]string, error) { return []string{p.source.List}, nil }

func (p *URLSourceProvider) Filter(wanted *advisory.Wanted, _ []string) (ByList, error) {
	data, err := PostPurls(p.ctx, p.dl, p.source.URL, transport.Options{}, wanted, []string{p.source.List})
	if err != nil {
		return nil, err
	}
	entries, ok := get(data, "filter").(*phpjson.Array)
	if !ok {
		entries = phpjson.NewArray()
	}
	return Build(phpjson.Pair(p.source.List, entries), wanted, "")
}

// ProviderSet is FilterListProviderSet: the URL sources of custom lists, then the repositories with filters.
type ProviderSet struct {
	providers   []Provider
	unreachable []error
}

// NewProviderSet is FilterListProviderSet::create. Repositories that are not providers are skipped.
func NewProviderSet(ctx context.Context, config policy.Config, repositories []any, dl Downloader) (*ProviderSet, error) {
	set := &ProviderSet{}
	for _, list := range config.CustomListsWithSources() {
		for _, source := range list.Sources {
			set.providers = append(set.providers, &URLSourceProvider{ctx, dl, source})
		}
	}
	for _, repo := range repositories {
		provider, ok := repo.(Provider)
		if !ok {
			continue
		}
		has, err := provider.HasFilter()
		if err != nil {
			if !isTransport(err) {
				return nil, err
			}
			set.unreachable = append(set.unreachable, err)
			continue
		}
		if has {
			set.providers = append(set.providers, provider)
		}
	}
	return set, nil
}

func isTransport(err error) bool {
	var transportError *transport.TransportError
	return errors.As(err, &transportError)
}

// Matching is getMatchingFilterLists: the entries of the configured lists for the packages' versions, and
// the messages of unreachable sources when those are ignored.
func (s *ProviderSet) Matching(pkgs []packages.Interface, lists []string, ignoreUnreachable bool) (ByList, []string, error) {
	wanted := WantedVersions(pkgs)
	var unreachable []string
	for _, err := range s.unreachable {
		if !ignoreUnreachable {
			return nil, nil, err
		}
		unreachable = append(unreachable, err.Error())
	}
	var filters ByList
	for _, provider := range s.providers {
		providerLists, err := provider.FilterLists()
		if err != nil {
			return nil, nil, err
		}
		var relevant []string
		for _, list := range lists {
			if slices.Contains(providerLists, list) {
				relevant = append(relevant, list)
			}
		}
		if len(relevant) == 0 {
			continue
		}
		result, err := provider.Filter(wanted, relevant)
		if err != nil {
			if !isTransport(err) || !ignoreUnreachable {
				return nil, nil, err
			}
			unreachable = append(unreachable, err.Error())
			continue
		}
		for _, list := range result {
			if !slices.Contains(lists, list.Name) || !slices.Contains(providerLists, list.Name) {
				continue
			}
			for _, entry := range list.Entries {
				constraint, ok := wanted.Get(entry.PackageName)
				if ok && entry.Constraint.Matches(constraint) {
					filters = filters.Add(list.Name, entry)
				}
			}
		}
	}
	slices.SortStableFunc(filters, func(a, b List) int { return strings.Compare(a.Name, b.Name) })
	return filters, unreachable, nil
}

// WantedVersions maps each package name to the versions of pkgs, skipping root aliases.
func WantedVersions(pkgs []packages.Interface) *advisory.Wanted {
	versions := map[string][]string{}
	var names []string
	for _, pkg := range pkgs {
		if alias, ok := pkg.(*packages.Alias); ok && alias.RootPackageAlias {
			continue
		}
		if _, ok := versions[pkg.Name()]; !ok {
			names = append(names, pkg.Name())
		}
		if !slices.Contains(versions[pkg.Name()], pkg.Version()) {
			versions[pkg.Name()] = append(versions[pkg.Name()], pkg.Version())
		}
	}
	wanted := advisory.NewWanted()
	for _, name := range names {
		var constraints []version.Constraint
		for _, v := range versions[name] {
			constraints = append(constraints, version.NewSingle(version.OpEQ, v))
		}
		wanted.Set(name, version.Create(constraints, false))
	}
	return wanted
}
