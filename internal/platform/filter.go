package platform

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/version"
)

type filterKind int

const (
	ignoreNothing filterKind = iota
	ignoreAll
	ignoreList
)

// Filter is Composer's PlatformRequirementFilter: which platform requirements --ignore-platform-req[s]
// lets an install skip. Only platform packages are ever ignored.
type Filter struct {
	kind       filterKind
	ignore     *regexp.Regexp
	upperBound *regexp.Regexp
	// requirements are the names IgnoreList got.
	requirements []string
}

// IgnoreNothing checks every platform requirement.
func IgnoreNothing() Filter { return Filter{kind: ignoreNothing} }

// IgnoreAll is --ignore-platform-reqs.
func IgnoreAll() Filter { return Filter{kind: ignoreAll} }

// IgnoreList is --ignore-platform-req: names with * globs, where a trailing + ignores only the upper bound.
func IgnoreList(requirements []string) Filter {
	var all, upperBound []string
	for _, requirement := range requirements {
		if name, ok := strings.CutSuffix(requirement, "+"); ok {
			upperBound = append(upperBound, name)
		} else {
			all = append(all, requirement)
		}
	}
	return Filter{kind: ignoreList, ignore: namesPattern(all), upperBound: namesPattern(upperBound),
		requirements: slices.Clone(requirements)}
}

// Requirements are the names an IgnoreList filter was made from.
func (f Filter) Requirements() []string { return slices.Clone(f.requirements) }

// String names the filter's rules, so caches can key on it.
func (f Filter) String() string {
	pattern := func(r *regexp.Regexp) string {
		if r == nil {
			return ""
		}
		return r.String()
	}
	return strconv.Itoa(int(f.kind)) + "\x00" + pattern(f.ignore) + "\x00" + pattern(f.upperBound)
}

// IgnoresAll reports whether this is the --ignore-platform-reqs filter.
func (f Filter) IgnoresAll() bool { return f.kind == ignoreAll }

// IsList reports whether this filter came from --ignore-platform-req names.
func (f Filter) IsList() bool { return f.kind == ignoreList }

// IsIgnored reports whether a requirement on req is skipped entirely.
func (f Filter) IsIgnored(req string) bool {
	switch f.kind {
	case ignoreAll:
		return packages.IsPlatformPackage(req)
	case ignoreList:
		return packages.IsPlatformPackage(req) && f.ignore.MatchString(req)
	}
	return false
}

// IsUpperBoundIgnored reports whether a requirement on req may be satisfied by higher versions.
func (f Filter) IsUpperBoundIgnored(req string) bool {
	switch f.kind {
	case ignoreAll:
		return f.IsIgnored(req)
	case ignoreList:
		return packages.IsPlatformPackage(req) && (f.ignore.MatchString(req) || f.upperBound.MatchString(req))
	}
	return false
}

// FilterConstraint is IgnoreListPlatformRequirementFilter::filterConstraint: with req's upper bound
// ignored, the constraint also allows anything from the end of its last numeric interval.
func (f Filter) FilterConstraint(req string, constraint version.Constraint, allowUpperBoundOverride bool) version.Constraint {
	if f.kind != ignoreList || !packages.IsPlatformPackage(req) {
		return constraint
	}
	if !allowUpperBoundOverride || !f.upperBound.MatchString(req) {
		return constraint
	}
	if f.ignore.MatchString(req) {
		return &version.MatchAll{}
	}
	numeric := version.GetIntervals(constraint).Numeric
	if len(numeric) == 0 {
		return constraint
	}
	end := numeric[len(numeric)-1].End
	if end.String() == version.NewSingle(version.OpLT, version.PositiveInfinityBound().Version).String() {
		return constraint
	}
	return version.NewMulti([]version.Constraint{constraint, version.NewSingle(version.OpGE, end.Version())}, false)
}

// namesPattern is BasePackage::packageNamesToRegexp: case-insensitive names where * matches anything.
// It only meets ASCII platform names, so non-ASCII names, which Go's (?i) would fold, are left out.
func namesPattern(names []string) *regexp.Regexp {
	var patterns []string
	for _, name := range names {
		if strings.ContainsFunc(name, func(r rune) bool { return r >= 0x80 }) {
			continue
		}
		patterns = append(patterns, strings.ReplaceAll(regexp.QuoteMeta(name), `\*`, ".*"))
	}
	return regexp.MustCompile(`(?i)^(?:` + strings.Join(patterns, "|") + `)$`)
}
