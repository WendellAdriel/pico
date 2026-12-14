// Package packages ports Composer's package model: links, packages, aliases, the array loader and dumper,
// the root package loader, and root version guessing.
package packages

import (
	"maps"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/version"
)

// Link types, as Composer names them in Link::TYPE_*.
const (
	Require    = "requires"
	DevRequire = "devRequires"
	Provide    = "provides"
	Conflict   = "conflicts"
	Replace    = "replaces"
)

// LinkKinds pairs each composer.json section with its link type, in Composer's order.
var LinkKinds = []struct{ Section, Type string }{
	{"require", Require}, {"conflict", Conflict}, {"provide", Provide}, {"replace", Replace}, {"require-dev", DevRequire},
}

// Link is a relation from one package to another: a requirement, conflict, provide or replace.
type Link struct {
	Source      string
	Target      string
	Constraint  version.Constraint
	Description string
	// PrettyConstraint is the constraint as written, such as "self.version" or "^1.0".
	PrettyConstraint string
}

// NewLink lowercases both names, and describes a dev requirement as Composer does.
func NewLink(source, target string, constraint version.Constraint, linkType, prettyConstraint string) *Link {
	description := linkType
	if linkType == DevRequire {
		description = "requires (for development)"
	}
	return &Link{asciiLower(source), asciiLower(target), constraint, description, prettyConstraint}
}

func (l *Link) String() string {
	return l.Source + " " + l.Description + " " + l.Target + " (" + l.Constraint.String() + ")"
}

// Links keeps a package's links in Composer's order. Composer keys them by target, except the extra
// self.version links an alias adds for provide, conflict and replace.
type Links []*Link

// Set replaces the link to the same target in place, or appends it.
func (l Links) Set(link *Link) Links {
	for i, existing := range l {
		if existing.Target == link.Target {
			l[i] = link
			return l
		}
	}
	return append(l, link)
}

// Get returns the link to a target.
func (l Links) Get(target string) (*Link, bool) {
	for _, link := range l {
		if link.Target == target {
			return link, true
		}
	}
	return nil, false
}

// Stabilities maps stability names to Composer's priorities: lower is more stable.
var Stabilities = map[string]int{"stable": 0, "RC": 5, "beta": 10, "alpha": 15, "dev": 20}

// StabilityNames lists the stabilities from most to least stable.
var StabilityNames = []string{"stable", "RC", "beta", "alpha", "dev"}

// Kind is the Composer class a package stands for.
type Kind int

const (
	KindPackage Kind = iota
	KindComplete
	KindRoot
)

// Interface is what packages and their aliases share, as Composer's PackageInterface.
type Interface interface {
	Name() string
	PrettyName() string
	Version() string
	PrettyVersion() string
	Stability() string
	IsDev() bool
	Links(linkType string) Links
	// Data is the package itself, or for an alias the package it aliases.
	Data() *Package
	// Names is getNames: the name, then the provided (when asked) and replaced names.
	Names(provides bool) []string
	Repository() Repository
	SetRepository(repo Repository) error
	// ID is the package's literal in the last solver pool that took it, or -1.
	ID() int
	SetID(id int)
}

// Package holds a package version's data. Values decoded from JSON stay PHP values (phpjson) so that
// dumping writes them back unchanged.
type Package struct {
	Kind Kind

	name, prettyName       string
	version, prettyVersion string
	stability              string
	links                  map[string]Links
	repository             Repository
	id                     int

	Type               string
	TargetDir          *string
	InstallationSource *string
	SourceType         *string
	SourceURL          *string
	SourceReference    *string
	SourceMirrors      any
	DistType           *string
	DistURL            *string
	DistReference      *string
	DistSha1Checksum   *string
	DistMirrors        any
	ReleaseDate        *time.Time
	PublishedDate      *time.Time
	Extra              *phpjson.Array
	Binaries           *phpjson.Array
	NotificationURL    *string
	Suggests           *phpjson.Array
	Autoload           any
	DevAutoload        any
	IncludePaths       any
	PhpExt             any
	IsDefaultBranch    bool
	TransportOptions   *phpjson.Array

	// CompletePackage.
	Repositories    *phpjson.Array
	License         *phpjson.Array
	Keywords        *phpjson.Array
	Authors         *phpjson.Array
	Description     *string
	Homepage        *string
	Scripts         *phpjson.Array
	Support         *phpjson.Array
	Funding         *phpjson.Array
	Abandoned       any
	ArchiveName     *string
	ArchiveExcludes *phpjson.Array

	// RootPackage.
	MinimumStability string
	PreferStable     bool
	StabilityFlags   *phpjson.Array
	Config           *phpjson.Array
	References       *phpjson.Array
	Aliases          []RootAlias
}

// RootAlias is an inline alias from the root requirements, such as "dev-main as 1.0.x-dev".
type RootAlias struct {
	Package, Version, Alias, AliasNormalized string
}

// RootPackageDefaultPrettyVersion is the version a root package gets when none can be found.
const RootPackageDefaultPrettyVersion = "1.0.0+no-version-set"

// New creates a package from its name, normalized version and version as written.
func New(kind Kind, name, normalized, pretty string) *Package {
	p := &Package{Kind: kind, prettyName: name, name: asciiLower(name), links: map[string]Links{}, id: -1}
	if kind == KindRoot {
		p.MinimumStability = "stable"
	}
	p.ReplaceVersion(normalized, pretty)
	return p
}

func (p *Package) Name() string          { return p.name }
func (p *Package) PrettyName() string    { return p.prettyName }
func (p *Package) Version() string       { return p.version }
func (p *Package) PrettyVersion() string { return p.prettyVersion }
func (p *Package) Stability() string     { return p.stability }
func (p *Package) IsDev() bool           { return p.stability == "dev" }
func (p *Package) Data() *Package        { return p }
func (p *Package) ID() int               { return p.id }
func (p *Package) SetID(id int)          { p.id = id }

func (p *Package) Links(linkType string) Links { return p.links[linkType] }

func (p *Package) SetLinks(linkType string, links Links) { p.links[linkType] = links }

// ReplaceVersion changes the version and the stability that follows from it.
func (p *Package) ReplaceVersion(normalized, pretty string) {
	p.version, p.prettyVersion = normalized, pretty
	p.stability = version.ParseStability(normalized)
}

// PackageType is the type, "library" when unset.
func (p *Package) PackageType() string {
	if p.Type == "" {
		return "library"
	}
	return p.Type
}

var dotSegments = lazyregexp.New(`(?:^|[\\/]+)\.\.?(?:[\\/]+|$)(?:\.\.?(?:[\\/]+|$))*`)

// CleanTargetDir is getTargetDir: the target-dir without "." and ".." segments or a leading slash.
func (p *Package) CleanTargetDir() *string {
	if p.TargetDir == nil {
		return nil
	}
	dir := *p.TargetDir
	if strings.Contains(dir, ".") {
		dir = dotSegments.ReplaceAllString(dir, "/")
	}
	dir = strings.TrimLeft(dir, "/")
	return &dir
}

var forgeDistURL = lazyregexp.New(`(?i)^https?://(?:(?:www\.)?bitbucket\.org|(api\.)?github\.com|(?:www\.)?gitlab\.com|codeberg\.org)/`)

// SetSourceDistReferences points the source, and a forge dist URL, at another commit.
func (p *Package) SetSourceDistReferences(reference string) {
	p.SourceReference = &reference
	if p.DistURL != nil {
		if url, _, ok := ReplaceDistURLReference(*p.DistURL, reference); ok {
			p.DistReference = &reference
			p.DistURL = &url
			return
		}
	}
	if p.DistReference != nil && *p.DistReference != "" && *p.DistReference != "0" {
		p.DistReference = &reference
	}
}

var sha1Ref = lazyregexp.New(`(?i)[a-f0-9]{40}`)

// ReplaceDistURLReference is replaceDistUrlReference: it swaps the commit hash in a forge dist URL for
// reference and counts the swaps, or reports false for a URL of another host. The swap is
// preg_replace('{(?<=/|sha=)[a-f0-9]{40}(?=/|(?:\.zip)?(?:$|\?))}i'), which RE2 cannot express: a 40-hex
// reference after "/" or "sha=", before "/", ".zip", "?" or the end.
func ReplaceDistURLReference(url, reference string) (string, int, bool) {
	if !forgeDistURL.MatchString(url) {
		return "", 0, false
	}
	var b strings.Builder
	last, count := 0, 0
	for _, m := range sha1Ref.FindAllStringIndex(url, -1) {
		before, after := url[:m[0]], url[m[1]:]
		if !strings.HasSuffix(before, "/") && !strings.HasSuffix(asciiLower(before), "sha=") {
			continue
		}
		if !strings.HasPrefix(after, "/") {
			if len(after) >= 4 && asciiLower(after[:4]) == ".zip" {
				after = after[4:]
			}
			if after != "" && after != "\n" && !strings.HasPrefix(after, "?") {
				continue
			}
		}
		b.WriteString(url[last:m[0]])
		b.WriteString(reference)
		last = m[1]
		count++
	}
	b.WriteString(url[last:])
	return b.String(), count, true
}

// Names is getNames: the package name, then the names it provides (when asked) and replaces.
func (p *Package) Names(provides bool) []string { return names(p, provides) }

func names(p Interface, provides bool) []string {
	result := []string{p.Name()}
	add := func(name string) {
		for _, existing := range result {
			if existing == name {
				return
			}
		}
		result = append(result, name)
	}
	if provides {
		for _, link := range p.Links(Provide) {
			add(link.Target)
		}
	}
	for _, link := range p.Links(Replace) {
		add(link.Target)
	}
	return result
}

// UniqueName is "name-version".
func UniqueName(p Interface) string { return p.Name() + "-" + p.Version() }

// PrettyString is "PrettyName PrettyVersion".
func PrettyString(p Interface) string { return p.PrettyName() + " " + p.PrettyVersion() }

// IsAbandoned is CompletePackage::isAbandoned: PHP truthiness of the abandoned value.
func (p *Package) IsAbandoned() bool { return phpjson.Truthy(p.Abandoned) }

// ReplacementPackage is the package an abandoned package names, if any.
func (p *Package) ReplacementPackage() (string, bool) {
	s, ok := p.Abandoned.(string)
	return s, ok
}

// Alias is AliasPackage: another version of a package, such as a branch alias. It shares the aliased
// package's data and rewrites self.version links to its own version.
type Alias struct {
	of                     *Package
	version, prettyVersion string
	stability              string
	links                  map[string]Links
	repository             Repository
	id                     int
	// RootPackageAlias marks an alias from the root's inline "x as y" requirements, not a RootAliasPackage.
	RootPackageAlias       bool
	HasSelfVersionRequires bool
}

// NewAlias aliases a package to another normalized and pretty version.
func NewAlias(of *Package, normalized, pretty string) *Alias {
	a := &Alias{of: of, version: normalized, prettyVersion: pretty, stability: version.ParseStability(normalized), links: map[string]Links{}, id: -1}
	for _, linkType := range []string{Require, DevRequire, Provide, Conflict, Replace} {
		a.links[linkType] = a.replaceSelfVersion(of.Links(linkType), linkType)
	}
	return a
}

func (a *Alias) Name() string { return a.of.name }

// PrettyName is the lowercase name: AliasPackage passes getName() to the base constructor.
func (a *Alias) PrettyName() string    { return a.of.name }
func (a *Alias) Version() string       { return a.version }
func (a *Alias) PrettyVersion() string { return a.prettyVersion }
func (a *Alias) Stability() string     { return a.stability }
func (a *Alias) IsDev() bool           { return a.stability == "dev" }
func (a *Alias) Data() *Package        { return a.of }
func (a *Alias) AliasOf() *Package     { return a.of }
func (a *Alias) ID() int               { return a.id }
func (a *Alias) SetID(id int)          { a.id = id }

func (a *Alias) Links(linkType string) Links { return a.links[linkType] }

// SetLinks is RootAliasPackage's setter: the alias rewrites self.version, the aliased package keeps them.
func (a *Alias) SetLinks(linkType string, links Links) {
	a.links[linkType] = a.replaceSelfVersion(links, linkType)
	a.of.SetLinks(linkType, links)
}

func (a *Alias) String() string {
	root := ""
	if a.RootPackageAlias {
		root = "root "
	}
	return UniqueName(a) + " (" + root + "alias of " + a.of.version + ")"
}

func (a *Alias) Names(provides bool) []string { return names(a, provides) }

// replaceSelfVersion pins self.version links to the alias version. Provide, conflict and replace keep
// the original link and gain a pinned one; require and require-dev are replaced in place.
func (a *Alias) replaceSelfVersion(links Links, linkType string) Links {
	pretty := a.prettyVersion
	if pretty == version.DefaultBranchAlias {
		pretty = a.of.prettyVersion
	}
	pinned := func(link *Link) *Link {
		constraint := version.NewSingle(version.OpEQ, a.version)
		constraint.SetPrettyString(pretty)
		return NewLink(link.Source, link.Target, constraint, linkType, pretty)
	}
	result := make(Links, 0, len(links))
	if linkType == Conflict || linkType == Provide || linkType == Replace {
		result = append(result, links...)
		for _, link := range links {
			if link.PrettyConstraint == "self.version" {
				result = append(result, pinned(link))
			}
		}
		return result
	}
	for _, link := range links {
		if link.PrettyConstraint == "self.version" {
			if linkType == Require {
				a.HasSelfVersionRequires = true
			}
			link = pinned(link)
		}
		result = append(result, link)
	}
	return result
}

// Clone is PHP's clone of a package: a copy outside any repository or pool. Cloning a root alias also
// clones the root package it aliases, as RootAliasPackage::__clone does.
func Clone(pkg Interface) Interface {
	switch p := pkg.(type) {
	case *Package:
		return p.clone()
	case *Alias:
		c := *p
		c.links = maps.Clone(p.links)
		c.repository, c.id = nil, -1
		if p.of.Kind == KindRoot {
			c.of = p.of.clone()
		}
		return &c
	}
	return pkg
}

func (p *Package) clone() *Package {
	c := *p
	c.links = maps.Clone(p.links)
	c.repository, c.id = nil, -1
	return &c
}
