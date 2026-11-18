package packages

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/version"
)

// Loader is Composer's ArrayLoader: it turns package data, as composer.json, packages.json, the lock
// file or installed.json hold it, into packages. Values are PHP arrays from phpjson.Decode(data, true).
type Loader struct {
	// LoadOptions keeps transport-options, as Composer does for the lock file and installed.json.
	LoadOptions bool
}

// Load creates one package, or its alias when the data defines a branch alias for this version.
func (l Loader) Load(config *phpjson.Array, kind Kind) (Interface, error) {
	p, err := l.create(config, kind)
	if err != nil {
		return nil, err
	}
	for _, link := range LinkKinds {
		section, ok := config.GetString(link.Section)
		if links, isArray := section.(*phpjson.Array); ok && isArray {
			parsed, err := ParseLinks(p.name, p.prettyVersion, link.Type, links)
			if err != nil {
				return nil, err
			}
			p.SetLinks(link.Type, parsed)
		}
	}
	return l.configure(p, config)
}

// LoadPackages loads many versions of packages, sharing parsed links between equal constraints.
func (l Loader) LoadPackages(versions []*phpjson.Array) ([]Interface, error) {
	cache := &linkCache{links: map[string]*Link{}, sections: map[linkSection]Links{}}
	result := make([]Interface, 0, len(versions))
	for _, config := range versions {
		p, err := l.create(config, KindComplete)
		if err != nil {
			return nil, err
		}
		if err := configureCachedLinks(cache, p, config); err != nil {
			return nil, err
		}
		loaded, err := l.configure(p, config)
		if err != nil {
			return nil, err
		}
		result = append(result, loaded)
	}
	return result, nil
}

func (l Loader) create(config *phpjson.Array, kind Kind) (*Package, error) {
	if !config.Isset("name") {
		return nil, errors.New("Unknown package has no name defined (" + phpjson.MustEncode(config, 0) + ").")
	}
	name := phpjson.ToString(get(config, "name"))
	rawVersion, ok := scalar(config, "version")
	if !ok {
		return nil, errors.New("Package " + name + " has no version defined.")
	}
	pretty := phpjson.ToString(rawVersion)

	var normalized string
	if v, ok := get(config, "version_normalized").(string); ok {
		normalized = v
		if normalized == version.DefaultBranchAlias {
			var err error
			if normalized, err = version.Normalize(pretty); err != nil {
				return nil, err
			}
		}
	} else {
		var err error
		if normalized, err = version.Normalize(pretty); err != nil {
			return nil, errors.New(`Failed to normalize version for package "` + name + `": ` + err.Error())
		}
	}
	return New(kind, name, normalized, pretty), nil
}

func (l Loader) configure(p *Package, config *phpjson.Array) (Interface, error) {
	name := phpjson.ToString(get(config, "name"))
	p.Type = "library"
	if config.Isset("type") {
		p.Type = asciiLower(phpjson.ToString(get(config, "type")))
	}
	p.TargetDir = optString(config, "target-dir")
	if extra, ok := get(config, "extra").(*phpjson.Array); ok {
		p.Extra = extra
	}
	if config.Isset("bin") {
		bins, ok := get(config, "bin").(*phpjson.Array)
		if !ok {
			bins = phpjson.List(get(config, "bin"))
		}
		trimmed := phpjson.NewArray()
		for _, key := range bins.Keys() {
			bin, _ := bins.Get(key)
			trimmed.Set(key, strings.TrimLeft(phpjson.ToString(bin), "/"))
		}
		p.Binaries = trimmed
	}
	p.InstallationSource = optString(config, "installation-source")
	if get(config, "default-branch") == true {
		p.IsDefaultBranch = true
	}

	if config.Isset("source") {
		source, _ := get(config, "source").(*phpjson.Array)
		if !source.Isset("type") || !source.Isset("url") || !source.Isset("reference") {
			return nil, fmt.Errorf("Package %s's source key should be specified as {\"type\": ..., \"url\": ..., \"reference\": ...},\n%s given.", name, phpjson.MustEncode(get(config, "source"), 0))
		}
		p.SourceType = optString(source, "type")
		p.SourceURL = optString(source, "url")
		p.SourceReference = optString(source, "reference")
		if source.Isset("mirrors") {
			p.SourceMirrors = get(source, "mirrors")
		}
	}
	if config.Isset("dist") {
		dist, _ := get(config, "dist").(*phpjson.Array)
		if !dist.Isset("type") || !dist.Isset("url") {
			return nil, fmt.Errorf("Package %s's dist key should be specified as {\"type\": ..., \"url\": ..., \"reference\": ..., \"shasum\": ...},\n%s given.", name, phpjson.MustEncode(get(config, "dist"), 0))
		}
		p.DistType = nonEmpty(optString(dist, "type"))
		p.DistURL = nonEmpty(optString(dist, "url"))
		p.DistReference = optString(dist, "reference")
		p.DistSha1Checksum = optString(dist, "shasum")
		if dist.Isset("mirrors") {
			p.DistMirrors = get(dist, "mirrors")
		}
	}

	if suggests, ok := get(config, "suggest").(*phpjson.Array); ok {
		suggests = suggests.Clone()
		for _, key := range suggests.Keys() {
			reason, _ := suggests.Get(key)
			if strings.Trim(phpjson.ToString(reason), phpTrimChars) == "self.version" {
				suggests.Set(key, p.prettyVersion)
			}
		}
		p.Suggests = suggests
	}
	if config.Isset("autoload") {
		p.Autoload = get(config, "autoload")
	}
	if config.Isset("autoload-dev") {
		p.DevAutoload = get(config, "autoload-dev")
	}
	if config.Isset("include-path") {
		p.IncludePaths = get(config, "include-path")
	}
	if config.Isset("php-ext") {
		p.PhpExt = get(config, "php-ext")
	}
	switch t := get(config, "time").(type) {
	case int64, string:
		if phpjson.Truthy(t) {
			p.ReleaseDate = ParseDate(phpjson.ToString(t))
		}
	}
	switch t := get(config, "published-time").(type) {
	case int64:
		p.PublishedDate = ParseDate(phpjson.ToString(t))
	case string:
		if t != "" {
			p.PublishedDate = ParseDate(t)
		}
	}
	if phpjson.Truthy(get(config, "notification-url")) {
		p.NotificationURL = optString(config, "notification-url")
	}

	if p.Kind != KindPackage {
		configureComplete(p, config)
	}

	if l.LoadOptions {
		if options, ok := get(config, "transport-options").(*phpjson.Array); ok {
			// Callables that only Composer's own code may set, never package data (GHSA-jhfp-4ppm-crmm).
			options = options.Clone()
			options.DeleteString("prevent_url_access_callable")
			options.DeleteString("prevent_ip_access_callable")
			p.TransportOptions = options
		}
	}

	alias, err := BranchAlias(config)
	if err != nil {
		return nil, err
	}
	if alias != "" {
		return NewAlias(p, alias, nineSevens.ReplaceAllString(alias, ".x")), nil
	}
	return p, nil
}

func configureComplete(p *Package, config *phpjson.Array) {
	if archive, ok := get(config, "archive").(*phpjson.Array); ok {
		if phpjson.Truthy(get(archive, "name")) {
			p.ArchiveName = optString(archive, "name")
		}
		if excludes, ok := get(archive, "exclude").(*phpjson.Array); ok && phpjson.Truthy(excludes) {
			p.ArchiveExcludes = excludes
		}
	}
	if scripts, ok := get(config, "scripts").(*phpjson.Array); ok {
		scripts = scripts.Clone()
		for _, key := range scripts.Keys() {
			listeners, _ := scripts.Get(key)
			scripts.Set(key, toArray(listeners))
		}
		p.Scripts = scripts
	}
	if description, ok := get(config, "description").(string); ok && phpjson.Truthy(description) {
		p.Description = &description
	}
	if homepage, ok := get(config, "homepage").(string); ok && phpjson.Truthy(homepage) {
		p.Homepage = &homepage
	}
	if keywords, ok := get(config, "keywords").(*phpjson.Array); ok && phpjson.Truthy(keywords) {
		strs := phpjson.NewArray()
		for _, key := range keywords.Keys() {
			keyword, _ := keywords.Get(key)
			strs.Set(key, phpjson.ToString(keyword))
		}
		p.Keywords = strs
	}
	if license := get(config, "license"); phpjson.Truthy(license) {
		p.License = toArray(license)
	}
	if authors, ok := get(config, "authors").(*phpjson.Array); ok && phpjson.Truthy(authors) {
		p.Authors = authors
	}
	if support, ok := get(config, "support").(*phpjson.Array); ok {
		p.Support = support
	}
	if funding, ok := get(config, "funding").(*phpjson.Array); ok && phpjson.Truthy(funding) {
		p.Funding = funding
	}
	if config.Isset("abandoned") {
		p.Abandoned = get(config, "abandoned")
	}
}

// linkCache holds the links made for one LoadPackages call: each link by package, section, target and
// constraint, and each whole section by its array, as expanded versions share the sections they repeat.
type linkCache struct {
	links    map[string]*Link
	sections map[linkSection]Links
}

type linkSection struct {
	name, kind string
	section    *phpjson.Array
}

func configureCachedLinks(cache *linkCache, p *Package, config *phpjson.Array) error {
	for _, kind := range LinkKinds {
		section, ok := get(config, kind.Section).(*phpjson.Array)
		if !ok {
			if config.Isset(kind.Section) {
				p.SetLinks(kind.Type, nil)
			}
			continue
		}
		sectionKey := linkSection{p.name, kind.Type, section}
		if links, ok := cache.sections[sectionKey]; ok {
			p.SetLinks(kind.Type, slices.Clone(links))
			continue
		}
		var links Links
		selfVersion := false
		for _, key := range section.Keys() {
			value, _ := section.Get(key)
			target := asciiLower(key.String())
			if target == p.name {
				continue
			}
			constraint, isString := value.(string)
			if !isString {
				return linkTypeError(p.name, kind.Type, target, value)
			}
			if constraint == "self.version" {
				selfVersion = true
				link, err := CreateLink(p.name, p.prettyVersion, kind.Type, target, constraint)
				if err != nil {
					return err
				}
				links = links.Set(link)
				continue
			}
			cacheKey := p.name + "\x00" + kind.Section + "\x00" + target + "\x00" + constraint
			link, cached := cache.links[cacheKey]
			if !cached {
				var err error
				if link, err = CreateLink(p.name, p.prettyVersion, kind.Type, target, constraint); err != nil {
					return err
				}
				cache.links[cacheKey] = link
			}
			links = links.Set(link)
		}
		// self.version links follow each version, so only sections without them are shared.
		if !selfVersion {
			cache.sections[sectionKey] = slices.Clone(links)
		}
		p.SetLinks(kind.Type, links)
	}
	return nil
}

// ParseLinks is ArrayLoader::parseLinks: one link per string constraint, other values skipped.
func ParseLinks(source, sourceVersion, linkType string, links *phpjson.Array) (Links, error) {
	var result Links
	for _, key := range links.Keys() {
		value, _ := links.Get(key)
		constraint, ok := value.(string)
		if !ok {
			continue
		}
		link, err := CreateLink(source, sourceVersion, linkType, asciiLower(key.String()), constraint)
		if err != nil {
			return nil, err
		}
		result = result.Set(link)
	}
	return result, nil
}

// CreateLink parses a link's constraint; self.version means the source package's own version.
func CreateLink(source, sourceVersion, linkType, target, prettyConstraint string) (*Link, error) {
	constraint := prettyConstraint
	if prettyConstraint == "self.version" {
		constraint = sourceVersion
	}
	parsed, err := version.ParseConstraints(constraint)
	if err != nil {
		return nil, errors.New("Link constraint in " + source + " " + linkType + " > " + target + ` should be a valid version constraint, got "` + constraint + `"`)
	}
	return NewLink(source, target, parsed, linkType, prettyConstraint), nil
}

// linkTypeError is for a constraint that is not a string. PHP stops with a TypeError there, before
// ArrayLoader's own message can show.
func linkTypeError(source, linkType, target string, value any) error {
	return fmt.Errorf("Link constraint in %s %s > %s should be a string, got %s", source, linkType, target, phpType(value))
}

var nineSevens = lazyregexp.New(`(\.9{7})+`)

// BranchAlias returns the normalized alias a dev version gets from extra.branch-alias, or 9999999-dev for
// a non-numeric default branch. It is empty when there is none.
func BranchAlias(config *phpjson.Array) (string, error) {
	raw, ok := scalar(config, "version")
	if !ok {
		return "", errors.New("no/invalid version defined")
	}
	v := phpjson.ToString(raw)
	if !strings.HasPrefix(v, "dev-") && !strings.HasSuffix(v, "-dev") {
		return "", nil
	}

	if aliases, ok := phpjson.Path(config, "extra", "branch-alias").(*phpjson.Array); ok {
		for _, key := range aliases.Keys() {
			source := key.String()
			targetValue, _ := aliases.Get(key)
			target := phpjson.ToString(targetValue)
			if !strings.HasSuffix(target, "-dev") {
				continue
			}
			validated := version.DefaultBranchAlias
			if target != version.DefaultBranchAlias {
				validated = version.NormalizeBranch(target[:len(target)-4])
			}
			if !strings.HasSuffix(validated, "-dev") || asciiLower(v) != asciiLower(source) {
				continue
			}
			sourcePrefix, sourceOK := version.ParseNumericAliasPrefix(source)
			targetPrefix, targetOK := version.ParseNumericAliasPrefix(target)
			if sourceOK && targetOK && !hasPrefixFold(targetPrefix, sourcePrefix) {
				continue
			}
			return validated, nil
		}
	}

	if get(config, "default-branch") == true {
		if _, numeric := version.ParseNumericAliasPrefix(strings.TrimPrefix(v, "v")); !numeric {
			return version.DefaultBranchAlias, nil
		}
	}
	return "", nil
}

func get(a *phpjson.Array, key string) any {
	v, _ := a.GetString(key)
	return v
}

// scalar is isset($config[key]) && is_scalar($config[key]).
func scalar(a *phpjson.Array, key string) (any, bool) {
	switch v := get(a, key).(type) {
	case string, int64, float64, bool:
		return v, true
	}
	return nil, false
}

func optString(a *phpjson.Array, key string) *string {
	v := get(a, key)
	if v == nil {
		return nil
	}
	s := phpjson.ToString(v)
	return &s
}

func nonEmpty(s *string) *string {
	if s == nil || *s == "" {
		return nil
	}
	return s
}

// toArray is PHP's (array) cast of a decoded JSON value.
func toArray(v any) *phpjson.Array {
	switch v := v.(type) {
	case *phpjson.Array:
		return v
	case nil:
		return phpjson.NewArray()
	}
	return phpjson.List(v)
}

// phpTrimChars are the characters PHP's trim strips by default.
const phpTrimChars = " \t\n\r\x00\v"

// asciiLower is PHP 8's strtolower, which only changes ASCII letters.
func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && asciiLower(s[:len(prefix)]) == asciiLower(prefix)
}

func phpType(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case int64:
		return "int"
	case float64:
		return "float"
	case *phpjson.Array:
		return "array"
	}
	return "string"
}
