// Package advisory ports Composer's security advisories (Composer\Advisory): the advisory data
// repositories provide, and the Auditor steps that ignore advisories and abandoned packages.
package advisory

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/version"
)

// Advisory is PartialSecurityAdvisory, SecurityAdvisory or IgnoredSecurityAdvisory.
type Advisory struct {
	PackageName string
	ID          string
	Affected    version.Constraint
	// Complete marks a SecurityAdvisory: the fields below are set only then.
	Complete   bool
	Title      string
	Sources    []Source
	ReportedAt time.Time
	CVE        *string
	Link       *string
	Severity   *string
	// Ignored marks an IgnoredSecurityAdvisory, with its reason.
	Ignored      bool
	IgnoreReason *string
}

// Source is one entry of an advisory's sources.
type Source struct{ Name, RemoteID string }

// Wanted maps package names to the versions to find advisories for, in insertion order.
type Wanted struct {
	names []string
	by    map[string]version.Constraint
}

// NewWanted is an empty map.
func NewWanted() *Wanted { return &Wanted{by: map[string]version.Constraint{}} }

// Set adds or replaces name's constraint.
func (w *Wanted) Set(name string, constraint version.Constraint) {
	if _, ok := w.by[name]; !ok {
		w.names = append(w.names, name)
	}
	w.by[name] = constraint
}

// Get returns name's constraint.
func (w *Wanted) Get(name string) (version.Constraint, bool) {
	c, ok := w.by[name]
	return c, ok
}

// Names lists the names in insertion order.
func (w *Wanted) Names() []string { return w.names }

// Without returns a copy without the names for which drop returns true.
func (w *Wanted) Without(drop func(name string) bool) *Wanted {
	out := NewWanted()
	for _, name := range w.names {
		if !drop(name) {
			out.Set(name, w.by[name])
		}
	}
	return out
}

// ByPackage holds advisories by package name, in order.
type ByPackage []Package

// Package is one package's advisories.
type Package struct {
	Name       string
	Advisories []*Advisory
}

// Add appends advisories to name's list.
func (b ByPackage) Add(name string, advisories ...*Advisory) ByPackage {
	if i := slices.IndexFunc(b, func(p Package) bool { return p.Name == name }); i >= 0 {
		b[i].Advisories = append(b[i].Advisories, advisories...)
		return b
	}
	return append(b, Package{name, advisories})
}

// Get returns name's advisories.
func (b ByPackage) Get(name string) []*Advisory {
	if i := slices.IndexFunc(b, func(p Package) bool { return p.Name == name }); i >= 0 {
		return b[i].Advisories
	}
	return nil
}

// Count is the number of advisories.
func (b ByPackage) Count() int {
	n := 0
	for _, p := range b {
		n += len(p.Advisories)
	}
	return n
}

// Merge is array_merge_recursive over each repository's advisories, sorted by package name like ksort.
func Merge(lists ...ByPackage) ByPackage {
	var merged ByPackage
	for _, list := range lists {
		for _, p := range list {
			merged = merged.Add(p.Name, p.Advisories...)
		}
	}
	slices.SortStableFunc(merged, func(a, b Package) int { return strings.Compare(a.Name, b.Name) })
	return merged
}

var leadingVersion = lazyregexp.New(`^([>=<^~]*[\d.]+)(?s:.*)`)

// includePreReleases reads an upper bound without a stability, such as <2.0.0, as <2.0.0-stable, so the
// pre-releases of a fixed version are affected, as semver advisories mean (Composer #13375, after 2.11.4).
// It is Composer's {(?<![<>=!])<\s*(v?\d+(?:\.\d+)*)(?![\w.@+*-])}i without lookaround, which Go lacks.
// A greedy scan is enough: a shorter version is always followed by a digit or a dot, which the
// lookahead refuses.
func includePreReleases(constraints string) string {
	var b strings.Builder
	for i := 0; i < len(constraints); i++ {
		if constraints[i] == '<' && (i == 0 || !strings.ContainsRune("<>=!", rune(constraints[i-1]))) {
			start := i + 1
			for start < len(constraints) && strings.IndexByte(" \t\n\v\f\r", constraints[start]) >= 0 {
				start++
			}
			end := start
			if end < len(constraints) && (constraints[end] == 'v' || constraints[end] == 'V') {
				end++
			}
			if digits := skipDigits(constraints, end); digits > end {
				end = digits
				for end < len(constraints) && constraints[end] == '.' {
					next := skipDigits(constraints, end+1)
					if next == end+1 {
						break
					}
					end = next
				}
				if end == len(constraints) || !versionContinues(constraints[end]) {
					b.WriteString("<" + constraints[start:end] + "-stable")
					i = end - 1
					continue
				}
			}
		}
		b.WriteByte(constraints[i])
	}
	return b.String()
}

func skipDigits(s string, i int) int {
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return i
}

// versionContinues is Composer's [\w.@+*-]: a character after which the version isn't complete.
func versionContinues(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("_.@+*-", c) >= 0
}

// Create is PartialSecurityAdvisory::create: an advisory from repository data. Affected versions that
// don't parse fall back to their leading version, then to a constraint no version matches.
func Create(packageName string, data *phpjson.Array) *Advisory {
	affectedValue, _ := data.GetString("affectedVersions")
	affectedVersions := phpjson.ToString(affectedValue)
	constraint, err := version.ParseConstraints(includePreReleases(affectedVersions))
	if err == nil {
		constraint.SetPrettyString(affectedVersions)
	} else {
		if constraint, err = version.ParseConstraints(leadingVersion.ReplaceAllString(affectedVersions, "$1")); err != nil {
			constraint = version.NewSingle(version.OpEQ, "0.0.0-invalid-version")
		}
	}
	id, _ := data.GetString("advisoryId")
	a := &Advisory{PackageName: packageName, ID: phpjson.ToString(id), Affected: constraint}
	title, _ := data.GetString("title")
	sources, _ := data.GetString("sources")
	reported, _ := data.GetString("reportedAt")
	if title == nil || sources == nil || reported == nil {
		return a
	}
	a.Complete = true
	a.Title = phpjson.ToString(title)
	if list, ok := sources.(*phpjson.Array); ok {
		for _, source := range list.Values() {
			if s, ok := source.(*phpjson.Array); ok {
				name, _ := s.GetString("name")
				remote, _ := s.GetString("remoteId")
				a.Sources = append(a.Sources, Source{phpjson.ToString(name), phpjson.ToString(remote)})
			}
		}
	}
	a.ReportedAt = parseReportedAt(phpjson.ToString(reported))
	a.CVE, a.Link, a.Severity = optionalString(data, "cve"), optionalString(data, "link"), optionalString(data, "severity")
	return a
}

func optionalString(data *phpjson.Array, key string) *string {
	value, _ := data.GetString(key)
	if value == nil {
		return nil
	}
	s := phpjson.ToString(value)
	return &s
}

// parseReportedAt reads the dates advisories use, in UTC.
func parseReportedAt(s string) time.Time {
	for _, layout := range []string{time.DateTime, time.RFC3339, "2006-01-02T15:04:05", time.DateOnly} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t
		}
	}
	// PHP rolls over out of range days, such as April 31.
	if t, ok := rollOver(s); ok {
		return t
	}
	return time.Time{}
}

var dateTimeParts = lazyregexp.New(`^(\d{4})-(\d{2})-(\d{2})[ T](\d{2}):(\d{2}):(\d{2})$`)

func rollOver(s string) (time.Time, bool) {
	m := dateTimeParts.FindStringSubmatch(s)
	if m == nil {
		return time.Time{}, false
	}
	n := make([]int, 6)
	for i := range n {
		n[i] = int(phpjson.ToInt(m[i+1]))
	}
	return time.Date(n[0], time.Month(n[1]), n[2], n[3], n[4], n[5], 0, time.UTC), true
}

// IsUnversionedBranch is RepositorySet::isUnversionedBranch.
func IsUnversionedBranch(normalizedVersion string) bool {
	return strings.HasPrefix(normalizedVersion, "dev-") || normalizedVersion == version.DefaultBranchAlias
}

// Provider is AdvisoryProviderInterface: a repository that publishes security advisories.
type Provider interface {
	HasSecurityAdvisories() (bool, error)
	SecurityAdvisories(wanted *Wanted, allowPartial bool) (ByPackage, error)
}

// Matching is RepositorySet::getMatchingSecurityAdvisories: the advisories the providers among repositories
// publish for the versions of pkgs, and the messages of unreachable repositories when those are ignored.
func Matching(repositories []any, pkgs []packages.Interface, allowPartial, ignoreUnreachable bool) (ByPackage, []string, error) {
	versions := map[string][]string{}
	wanted := NewWanted()
	for _, pkg := range pkgs {
		// Root aliases are not actual versions, so advisories don't apply to them.
		if alias, ok := pkg.(*packages.Alias); ok && alias.RootPackageAlias || IsUnversionedBranch(pkg.Version()) {
			continue
		}
		if !slices.Contains(versions[pkg.Name()], pkg.Version()) {
			versions[pkg.Name()] = append(versions[pkg.Name()], pkg.Version())
			wanted.Set(pkg.Name(), nil)
		}
	}
	for _, name := range wanted.Names() {
		constraints := make([]version.Constraint, 0, len(versions[name]))
		for _, v := range versions[name] {
			constraints = append(constraints, version.NewSingle(version.OpEQ, v))
		}
		wanted.Set(name, version.Create(constraints, false))
	}
	var lists []ByPackage
	var unreachable []string
	for _, repo := range repositories {
		provider, ok := repo.(Provider)
		if !ok {
			continue
		}
		advisories, err := providerAdvisories(provider, wanted, allowPartial)
		if err != nil {
			var transportError *transport.TransportError
			if !ignoreUnreachable || !errors.As(err, &transportError) {
				return nil, nil, err
			}
			unreachable = append(unreachable, err.Error())
			continue
		}
		lists = append(lists, advisories)
	}
	return Merge(lists...), unreachable, nil
}

func providerAdvisories(provider Provider, wanted *Wanted, allowPartial bool) (ByPackage, error) {
	has, err := provider.HasSecurityAdvisories()
	if err != nil || !has {
		return nil, err
	}
	return provider.SecurityAdvisories(wanted, allowPartial)
}
