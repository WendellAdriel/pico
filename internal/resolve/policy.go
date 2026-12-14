package resolve

import (
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpsort"
	"github.com/WendellAdriel/pico/internal/version"
)

// Policy picks which of several candidate packages the solver tries first.
type Policy interface {
	// SelectPreferredPackages orders the literals best first and drops the ones never worth trying.
	// requiredPackage is the name the literals were found for, or "".
	SelectPreferredPackages(pool *Pool, literals []int, requiredPackage string) []int
}

// DefaultPolicy is Composer's DefaultPolicy: highest version first (lowest with prefer-lowest), stable
// first with prefer-stable, aliases before what they alias and originals before replacers.
type DefaultPolicy struct {
	preferStable            bool
	preferLowest            bool
	preferDevOverPrerelease bool
	preferredVersions       map[string]string
	resultCache             map[*Pool]map[string][]int
	sortingCache            map[*Pool]map[string]int
}

// NewDefaultPolicy builds the policy. preferredVersions, when not nil, maps names to the normalized
// version a partial update should keep. COMPOSER_PREFER_DEV_OVER_PRERELEASE is read from the environment.
func NewDefaultPolicy(preferStable, preferLowest bool, preferredVersions map[string]string) *DefaultPolicy {
	return &DefaultPolicy{
		preferStable:            preferStable,
		preferLowest:            preferLowest,
		preferDevOverPrerelease: phpTruthy(os.Getenv("COMPOSER_PREFER_DEV_OVER_PRERELEASE")),
		preferredVersions:       preferredVersions,
		resultCache:             map[*Pool]map[string][]int{},
		sortingCache:            map[*Pool]map[string]int{},
	}
}

// fresh is a copy of the policy with empty caches, for use on another goroutine. The caches only
// remember results, so the copy selects the same packages.
func (p *DefaultPolicy) fresh() *DefaultPolicy {
	c := *p
	c.resultCache = map[*Pool]map[string][]int{}
	c.sortingCache = map[*Pool]map[string]int{}
	return &c
}

func phpTruthy(s string) bool { return s != "" && s != "0" }

// VersionCompare reports whether a's version relates to b's by the operator, stability first when
// prefer-stable is on.
func (p *DefaultPolicy) VersionCompare(a, b packages.Interface, operator version.Op) bool {
	if stabilityA, stabilityB := a.Stability(), b.Stability(); p.preferStable && stabilityA != stabilityB {
		if p.preferLowest && p.preferDevOverPrerelease && stabilityA != "stable" && stabilityB != "stable" {
			if stabilityA == "dev" {
				stabilityA = "stable"
			}
			if stabilityB == "dev" {
				stabilityB = "stable"
			}
		}
		return packages.Stabilities[stabilityA] < packages.Stabilities[stabilityB]
	}
	if (a.IsDev() && strings.HasPrefix(a.Version(), "dev-")) || (b.IsDev() && strings.HasPrefix(b.Version(), "dev-")) {
		return version.NewSingle(operator, b.Version()).MatchSpecific(version.NewSingle(version.OpEQ, a.Version()), true)
	}
	return version.Match(version.NewSingle(operator, b.Version()), version.OpEQ, a.Version())
}

// SelectPreferredPackages implements Policy.
func (p *DefaultPolicy) SelectPreferredPackages(pool *Pool, literals []int, requiredPackage string) []int {
	literals = slices.Clone(literals)
	slices.Sort(literals)
	keyParts := make([]string, len(literals))
	for i, literal := range literals {
		keyParts[i] = strconv.Itoa(literal)
	}
	resultKey := strings.Join(keyParts, ",") + ":" + requiredPackage
	if cached, ok := p.resultCache[pool][resultKey]; ok {
		return cached
	}
	if p.sortingCache[pool] == nil {
		p.sortingCache[pool] = map[string]int{}
		p.resultCache[pool] = map[string][]int{}
	}
	sortingCache := p.sortingCache[pool]
	compare := func(prefix string, ignoreReplace bool) func(a, b int) int {
		return func(a, b int) int {
			key := prefix + strconv.Itoa(a) + "." + strconv.Itoa(b) + ":" + requiredPackage
			if result, ok := sortingCache[key]; ok {
				return result
			}
			result := p.CompareByPriority(pool, pool.LiteralToPackage(a), pool.LiteralToPackage(b), requiredPackage, ignoreReplace)
			sortingCache[key] = result
			return result
		}
	}

	var groups orderedMap[[]int]
	for _, literal := range literals {
		name := pool.LiteralToPackage(literal).Name()
		group, _ := groups.get(name)
		groups.set(name, append(group, literal))
	}
	var selected []int
	for _, name := range groups.keyList() {
		group, _ := groups.get(name)
		phpsort.Usort(group, compare("i", true))
		group = p.pruneToBestVersion(pool, group)
		group = pruneRemoteAliases(pool, group)
		selected = append(selected, group...)
	}
	phpsort.Usort(selected, compare("", false))
	p.resultCache[pool][resultKey] = selected
	return selected
}

// CompareByPriority orders two candidates: aliases first, originals before replacers, then replacers
// from the required package's vendor, then pool order.
func (p *DefaultPolicy) CompareByPriority(_ *Pool, a, b packages.Interface, requiredPackage string, ignoreReplace bool) int {
	if a.Name() == b.Name() {
		_, aAliased := a.(*packages.Alias)
		_, bAliased := b.(*packages.Alias)
		if aAliased && !bAliased {
			return -1
		}
		if !aAliased && bAliased {
			return 1
		}
	}
	if !ignoreReplace {
		if replaces(a, b) {
			return 1
		}
		if replaces(b, a) {
			return -1
		}
		if vendor, _, found := strings.Cut(requiredPackage, "/"); found {
			aSameVendor := strings.HasPrefix(a.Name(), vendor)
			bSameVendor := strings.HasPrefix(b.Name(), vendor)
			if aSameVendor != bSameVendor {
				if aSameVendor {
					return -1
				}
				return 1
			}
		}
	}
	switch {
	case a.ID() == b.ID():
		return 0
	case a.ID() < b.ID():
		return -1
	default:
		return 1
	}
}

func replaces(source, target packages.Interface) bool {
	for _, link := range source.Links(packages.Replace) {
		if link.Target == target.Name() {
			return true
		}
	}
	return false
}

func (p *DefaultPolicy) pruneToBestVersion(pool *Pool, literals []int) []int {
	if p.preferredVersions != nil {
		if preferred, ok := p.preferredVersions[pool.LiteralToPackage(literals[0]).Name()]; ok {
			var best []int
			for _, literal := range literals {
				if pool.LiteralToPackage(literal).Version() == preferred {
					best = append(best, literal)
				}
			}
			if len(best) > 0 {
				return best
			}
		}
	}
	operator := version.OpGT
	if p.preferLowest {
		operator = version.OpLT
	}
	best := []int{literals[0]}
	bestPackage := pool.LiteralToPackage(literals[0])
	for _, literal := range literals[1:] {
		pkg := pool.LiteralToPackage(literal)
		if p.VersionCompare(pkg, bestPackage, operator) {
			bestPackage = pkg
			best = []int{literal}
		} else if p.VersionCompare(pkg, bestPackage, version.OpEQ) {
			best = append(best, literal)
		}
	}
	return best
}

func isRootPackageAlias(pkg packages.Interface) bool {
	alias, ok := pkg.(*packages.Alias)
	return ok && alias.RootPackageAlias
}

func pruneRemoteAliases(pool *Pool, literals []int) []int {
	if !slices.ContainsFunc(literals, func(literal int) bool { return isRootPackageAlias(pool.LiteralToPackage(literal)) }) {
		return literals
	}
	var selected []int
	for _, literal := range literals {
		if isRootPackageAlias(pool.LiteralToPackage(literal)) {
			selected = append(selected, literal)
		}
	}
	return selected
}
