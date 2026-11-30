package filterlist

import (
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/policy"
	"github.com/WendellAdriel/pico/internal/version"
)

// Map holds entries by package name, then list name, sorted by package name.
type Map []PackageEntries

// PackageEntries are one package's entries by list.
type PackageEntries struct {
	Package string
	Lists   ByList
}

func (m Map) get(name string) (ByList, bool) {
	i := slices.IndexFunc(m, func(p PackageEntries) bool { return p.Package == name })
	if i < 0 {
		return nil, false
	}
	return m[i].Lists, true
}

// Collect is FilterListAuditor::collectFilterLists: the providers' entries for pkgs, by package and list.
func Collect(pkgs []packages.Interface, set *ProviderSet, lists []string, ignoreUnreachable bool) (Map, []string, error) {
	filter, unreachable, err := set.Matching(pkgs, lists, ignoreUnreachable)
	if err != nil {
		return nil, nil, err
	}
	var m Map
	for _, list := range filter {
		for _, entry := range list.Entries {
			i := slices.IndexFunc(m, func(p PackageEntries) bool { return p.Package == entry.PackageName })
			if i < 0 {
				m = append(m, PackageEntries{Package: entry.PackageName})
				i = len(m) - 1
			}
			m[i].Lists = m[i].Lists.Add(entry.List, entry)
		}
	}
	slices.SortStableFunc(m, func(a, b PackageEntries) int { return strings.Compare(a.Package, b.Package) })
	return m, unreachable, nil
}

// OnlyLists is FilterListPoolFilter::filterMapByListNames.
func (m Map) OnlyLists(names []string) Map {
	var filtered Map
	for _, p := range m {
		var lists ByList
		for _, list := range p.Lists {
			if slices.Contains(names, list.Name) {
				lists = append(lists, list)
			}
		}
		if len(lists) > 0 {
			filtered = append(filtered, PackageEntries{p.Package, lists})
		}
	}
	return filtered
}

// MatchingAuditEntries is getMatchingAuditEntries.
func MatchingAuditEntries(pkg packages.Interface, m Map, config policy.Config) []*Entry {
	return matchingEntries(pkg, m, config.ActiveAuditFilterLists(), policy.OnAudit)
}

// MatchingBlockEntries is getMatchingBlockEntries.
func MatchingBlockEntries(pkg packages.Interface, m Map, config policy.Config, scope string) []*Entry {
	return matchingEntries(pkg, m, config.ActiveBlockFilterLists(scope), policy.OnBlock)
}

func matchingEntries(pkg packages.Interface, m Map, active []policy.List, operation string) []*Entry {
	if pkg.Data().Kind == packages.KindRoot || len(m) == 0 {
		return nil
	}
	activeList := func(name string) (policy.List, bool) {
		i := slices.IndexFunc(active, func(l policy.List) bool { return l.Name == name })
		if i < 0 {
			return policy.List{}, false
		}
		return active[i], true
	}
	if malware, ok := activeList(policy.Malware); ok {
		m = withoutIgnoredSources(m, malware.IgnoreSource)
	}
	var ignoredNames []string
	for _, list := range active {
		for _, entry := range list.IgnoreFor(operation) {
			ignoredNames = append(ignoredNames, entry.Package)
		}
	}
	ignored := packages.NamesToRegexp(ignoredNames)
	pkgConstraint := version.NewSingle(version.OpEQ, pkg.Version())
	var matching []*Entry
	for _, name := range pkg.Names(false) {
		lists, ok := m.get(name)
		if !ok {
			continue
		}
		checkIgnores := ignored.MatchString(name)
		for _, list := range lists {
			config, ok := activeList(list.Name)
			if !ok || checkIgnores && isIgnored(name, pkgConstraint, config, operation) {
				continue
			}
			for _, entry := range list.Entries {
				if entry.Constraint.Matches(pkgConstraint) {
					matching = append(matching, entry)
				}
			}
		}
	}
	return matching
}

func isIgnored(name string, pkgConstraint version.Constraint, list policy.List, operation string) bool {
	for _, entry := range list.IgnoreFor(operation) {
		for _, rule := range entry.Rules {
			if rule.Matches(name) && rule.Constraint.Matches(pkgConstraint) {
				return true
			}
		}
	}
	return false
}

// withoutIgnoredSources is applyMalwareIgnoreSource: malware entries from ignored sources are dropped.
func withoutIgnoredSources(m Map, sources []string) Map {
	if len(sources) == 0 {
		return m
	}
	var filtered Map
	for _, p := range m {
		var lists ByList
		for _, list := range p.Lists {
			if list.Name != policy.Malware {
				lists = append(lists, list)
				continue
			}
			var kept []*Entry
			for _, entry := range list.Entries {
				if entry.Source == nil || !slices.Contains(sources, *entry.Source) {
					kept = append(kept, entry)
				}
			}
			if len(kept) > 0 {
				lists = append(lists, List{list.Name, kept})
			}
		}
		if len(lists) > 0 {
			filtered = append(filtered, PackageEntries{p.Package, lists})
		}
	}
	return filtered
}
