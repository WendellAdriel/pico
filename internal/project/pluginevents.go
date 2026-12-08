package project

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/WendellAdriel/pico/internal/download"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/script"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// stabilityValues are BasePackage::STABILITIES.
var stabilityValues = map[string]int{"stable": 0, "RC": 5, "beta": 10, "alpha": 15, "dev": 20}

// prePoolCreate dispatches pre-pool-create with the pool's packages, and keeps what the plugins leave.
func (p *Project) prePoolCreate(e *resolve.PrePoolCreateEvent) error {
	d, err := p.Scripts()
	if err != nil {
		return err
	}
	var result struct {
		Packages     []json.RawMessage `json:"packages"`
		Unacceptable []json.RawMessage `json:"unacceptable"`
	}
	_, err = d.Dispatch(&script.Event{Name: "pre-pool-create", DevMode: true,
		Data: func() (*script.EventData, error) {
			data := &script.EventData{Kind: "prePoolCreate", Packages: script.EncodePool(e.Packages), Unacceptable: dumpAll(e.UnacceptableFixedPackages),
				Requires: map[string]string{}, Stabilities: map[string]int{}, StabilityFlags: e.StabilityFlags, RootReferences: e.RootReferences}
			// The rejected packages' places follow the pool's, as in the host's list of both.
			data.RootAt, data.RootAliasAt, data.Aliases = poolAliases(append(slices.Clone(e.Packages), e.UnacceptableFixedPackages...))
			for _, require := range e.Request.Requires() {
				data.Requires[require.Name] = "*"
				if require.Constraint != nil {
					data.Requires[require.Name] = require.Constraint.PrettyString()
				}
			}
			for name, accepted := range e.AcceptableStabilities {
				if accepted {
					data.Stabilities[name] = stabilityValues[name]
				}
			}
			aliases := []map[string]string{}
			for _, alias := range e.RootAliases {
				aliases = append(aliases, map[string]string{"package": alias.Package, "version": alias.Version, "alias": alias.Alias, "alias_normalized": alias.AliasNormalized})
			}
			data.RootAliases = aliases
			return data, nil
		},
		OnEnd: func(raw json.RawMessage) error { return json.Unmarshal(raw, &result) },
	})
	if err != nil || result.Packages == nil {
		return err
	}
	all := append(slices.Clone(e.Packages), e.UnacceptableFixedPackages...)
	if e.Packages, err = poolPackages(result.Packages, all); err != nil {
		return err
	}
	e.UnacceptableFixedPackages, err = poolPackages(result.Unacceptable, all)
	return err
}

// poolAliases finds the root package and its alias in a pool, and the places of the other aliases with
// the packages they alias, which the host cannot tell from their dumps.
func poolAliases(list []packages.Interface) (rootAt, rootAliasAt *int, aliases []script.PoolAlias) {
	places := map[*packages.Package]int{}
	for i, pkg := range list {
		if _, alias := pkg.(*packages.Alias); !alias {
			places[pkg.Data()] = i
		}
	}
	for i, pkg := range list {
		alias, isAlias := pkg.(*packages.Alias)
		switch {
		case pkg.Data().Kind == packages.KindRoot && isAlias:
			rootAliasAt = &i
		case pkg.Data().Kind == packages.KindRoot:
			rootAt = &i
		case isAlias:
			of, found := places[alias.AliasOf()]
			if !found {
				of = -1
			}
			aliases = append(aliases, script.PoolAlias{At: i, Of: of, Version: alias.Version(), PrettyVersion: alias.PrettyVersion(), RootAlias: alias.RootPackageAlias})
		}
	}
	return rootAt, rootAliasAt, aliases
}

// poolPackages maps the host's pool list back to Go packages: an index names one Go sent, an index with a
// dump one a listener edited, which keeps the sent package's repository as Composer's object does, and any
// other object is a package a plugin created.
func poolPackages(list []json.RawMessage, sent []packages.Interface) ([]packages.Interface, error) {
	result := make([]packages.Interface, 0, len(list))
	for _, raw := range list {
		var index int
		if json.Unmarshal(raw, &index) == nil {
			if index < 0 || index >= len(sent) {
				return nil, errors.New("the host returned an unknown pool package")
			}
			result = append(result, sent[index])
			continue
		}
		var edited struct {
			Of   *int            `json:"of"`
			Dump json.RawMessage `json:"dump"`
		}
		var from packages.Interface
		if json.Unmarshal(raw, &edited) == nil && edited.Of != nil && len(edited.Dump) > 0 {
			if *edited.Of < 0 || *edited.Of >= len(sent) {
				return nil, errors.New("the host returned an unknown pool package")
			}
			from, raw = sent[*edited.Of], edited.Dump
		}
		value, err := decodeJSON(raw)
		if err != nil {
			return nil, err
		}
		config, ok := value.(*phpjson.Array)
		if !ok {
			return nil, errors.New("the host returned an invalid pool package")
		}
		pkg, err := packages.Loader{}.Load(config, packages.KindComplete)
		if err != nil {
			return nil, err
		}
		if from != nil && from.Repository() != nil {
			if err := pkg.SetRepository(from.Repository()); err != nil {
				return nil, err
			}
		}
		result = append(result, pkg)
	}
	return result, nil
}

// preFileDownload dispatches pre-file-download for a package dist and returns what the plugins left.
// Downloads run in parallel, so dispatches take turns.
func (p *Project) preFileDownload(dist download.Dist, url string) (download.FileDownload, error) {
	var result struct {
		URL                     *string         `json:"url"`
		CacheKey                *string         `json:"cacheKey"`
		PackageTransportOptions json.RawMessage `json:"packageTransportOptions"`
		PackageChanged          bool            `json:"packageChanged"`
	}
	event := download.FileDownload{URL: url}
	err := p.fileDownloadEvent("pre-file-download", &script.EventData{Kind: "preFileDownload", URL: url, Type: "package"}, dist,
		func(raw json.RawMessage) error { return json.Unmarshal(raw, &result) })
	if err != nil || result.URL == nil {
		return event, err
	}
	if result.PackageChanged {
		return event, ui.Failure("A pre-file-download listener changed the package "+dist.Name+" it downloads. Pico cannot apply this change.",
			ui.Escape("Pico can't apply a change to "+dist.Name),
			"A plugin changed the package during pre-file-download, beyond its transport options.",
			"Run with --no-plugins to install without plugins.").Err()
	}
	event.URL, event.CacheKey = *result.URL, result.CacheKey
	if len(result.PackageTransportOptions) > 0 {
		decoded, err := phpjson.Decode(result.PackageTransportOptions, false)
		if err != nil {
			return event, err
		}
		options, _ := decoded.(*phpjson.Array)
		opts := transport.OptionsFrom(options)
		event.Options = &opts
		// Composer's listeners edit the package it installs, so installed.json keeps the options.
		if pkg, ok := dist.Package.(packages.Interface); ok {
			pkg.Data().TransportOptions = options
		}
	}
	return event, nil
}

// postFileDownload dispatches post-file-download once a package dist is on disk.
func (p *Project) postFileDownload(dist download.Dist, fileName, url string) error {
	data := &script.EventData{Kind: "postFileDownload", URL: url, Type: "package", FileName: &fileName}
	if dist.Shasum != "" {
		data.Checksum = &dist.Shasum
	}
	return p.fileDownloadEvent("post-file-download", data, dist, nil)
}

func (p *Project) fileDownloadEvent(name string, data *script.EventData, dist download.Dist, onEnd func(json.RawMessage) error) error {
	p.downloadEvents.Lock()
	defer p.downloadEvents.Unlock()
	d, err := p.Scripts()
	if err != nil {
		return err
	}
	_, err = d.Dispatch(&script.Event{Name: name, DevMode: true, OnEnd: onEnd, Data: func() (*script.EventData, error) {
		if pkg, ok := dist.Package.(packages.Interface); ok {
			data.Package = dumpPackage(pkg)
		}
		return data, nil
	}})
	return err
}

// metadataEvents dispatches the download events of repository metadata, as ComposerRepository does.
type metadataEvents struct{ p *Project }

// PreFileDownload implements repository.FileEvents.
func (m metadataEvents) PreFileDownload(repo *repository.Composer, url string) (string, *phpjson.Array, error) {
	sent := phpjson.MustEncode(repo.RawOptions(), 0)
	var result struct {
		URL              *string         `json:"url"`
		TransportOptions json.RawMessage `json:"transportOptions"`
	}
	data := &script.EventData{Kind: "preFileDownload", URL: url, Type: "metadata", Repository: repo.URL(), TransportOptions: json.RawMessage(sent)}
	if err := m.p.metadataEvent("pre-file-download", data, func(raw json.RawMessage) error { return json.Unmarshal(raw, &result) }); err != nil {
		return url, nil, err
	}
	if result.URL != nil {
		url = *result.URL
	}
	if len(result.TransportOptions) == 0 {
		return url, nil, nil
	}
	decoded, err := phpjson.Decode(result.TransportOptions, false)
	if err != nil {
		return url, nil, err
	}
	options, ok := decoded.(*phpjson.Array)
	if !ok || phpjson.MustEncode(options, 0) == sent {
		return url, nil, nil
	}
	return url, options, nil
}

// PostFileDownload implements repository.FileEvents.
func (m metadataEvents) PostFileDownload(repo *repository.Composer, url string, checksum *string, resp *transport.Response) error {
	data := &script.EventData{Kind: "postFileDownload", URL: url, Type: "metadata", Repository: repo.URL(), Checksum: checksum,
		Response: &script.EventResponse{URL: resp.URL, Status: resp.StatusCode, Headers: nonNilStrings(resp.Headers), Body: string(resp.Body)}}
	return m.p.metadataEvent("post-file-download", data, nil)
}

func nonNilStrings(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

func (p *Project) metadataEvent(name string, data *script.EventData, onEnd func(json.RawMessage) error) error {
	p.downloadEvents.Lock()
	defer p.downloadEvents.Unlock()
	d, err := p.Scripts()
	if err != nil {
		return err
	}
	_, err = d.Dispatch(&script.Event{Name: name, DevMode: true, OnEnd: onEnd, Data: func() (*script.EventData, error) { return data, nil }})
	return err
}
