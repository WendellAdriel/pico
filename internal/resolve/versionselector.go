package resolve

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/policy"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// VersionSelector is Composer's VersionSelector.
type VersionSelector struct {
	set                 *RepositorySet
	platformConstraints map[string][]version.Constraint
	// PHPVersion is the running PHP's major.minor.release, for ext- packages versioned with PHP.
	PHPVersion string
	// Cooldown, when set, skips the versions still in its cooldown period. Now is the time it counts
	// back from; zero means the current time.
	Cooldown *policy.List
	Now      time.Time
	// ShowWarnings, when set, decides which skipped candidates FindBestCandidate warns about. Nil warns
	// about all of them.
	ShowWarnings func(packages.Interface) bool
	// withheld are the candidates the last FindBestCandidate call withheld for the cooldown, and
	// platformRejected those it skipped for their platform requirements.
	withheld         []Withheld
	platformRejected []packages.Interface
}

// Withheld is a candidate the cooldown withheld, with the date it was released.
type Withheld struct {
	Package     packages.Interface
	ReleaseDate time.Time
}

// WithoutCooldown is a copy that ignores the cooldown, for diagnostics the cooldown must not hide.
func (s *VersionSelector) WithoutCooldown() *VersionSelector {
	copied := *s
	copied.Cooldown, copied.withheld = nil, nil
	return &copied
}

// Withheld is getWithheldCandidates: every candidate the last FindBestCandidate call withheld.
func (s *VersionSelector) Withheld() []Withheld { return s.withheld }

// PlatformRejected is getPlatformRejectedCandidates: the candidates the last FindBestCandidate call
// skipped for their platform requirements.
func (s *VersionSelector) PlatformRejected() []packages.Interface { return s.platformRejected }

func (s *VersionSelector) warns(pkg packages.Interface) bool {
	return s.ShowWarnings == nil || s.ShowWarnings(pkg)
}

// FirstClearingWithheld is getFirstClearingWithheldCandidate: the withheld candidate that becomes
// available first, or nil.
func (s *VersionSelector) FirstClearingWithheld() *Withheld {
	var first *Withheld
	for i, w := range s.withheld {
		if first == nil || w.ReleaseDate.Before(first.ReleaseDate) {
			first = &s.withheld[i]
		}
	}
	return first
}

// NewVersionSelector picks from set. A platform repository, when given, rules out candidates whose
// platform requirements it cannot meet.
func NewVersionSelector(set *RepositorySet, platformRepo *repository.Platform) (*VersionSelector, error) {
	s := &VersionSelector{set: set, platformConstraints: map[string][]version.Constraint{}}
	if platformRepo == nil {
		return s, nil
	}
	pkgs, err := platformRepo.Packages()
	if err != nil {
		return nil, err
	}
	for _, pkg := range pkgs {
		s.platformConstraints[pkg.Name()] = append(s.platformConstraints[pkg.Name()], version.NewSingle(version.OpEQ, pkg.Version()))
	}
	return s, nil
}

// FindBestCandidate returns the version of name that a require without a constraint would pick, or nil.
// Warnings about platform requirements go to io when it is set.
func (s *VersionSelector) FindBestCandidate(name, targetVersion, preferredStability string, filter platform.Filter, repoSetFlags int, io *ui.IO) (packages.Interface, error) {
	minPriority, ok := packages.Stabilities[preferredStability]
	if !ok {
		return nil, errors.New("Expected a valid stability name as 3rd argument, got " + preferredStability)
	}
	var constraint version.Constraint
	if targetVersion != "" {
		parsed, err := version.ParseConstraints(targetVersion)
		if err != nil {
			return nil, err
		}
		constraint = parsed
	}
	candidates, err := s.set.FindPackages(strings.ToLower(name), constraint, repoSetFlags)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(candidates, func(a, b packages.Interface) int {
		aPriority, bPriority := packages.Stabilities[a.Stability()], packages.Stabilities[b.Stability()]
		switch {
		case minPriority < aPriority && bPriority < aPriority:
			return 1
		case minPriority < aPriority && aPriority < bPriority:
			return -1
		case minPriority >= aPriority && minPriority < bPriority:
			return -1
		}
		return version.CompareVersions(b.Version(), a.Version())
	})

	s.withheld, s.platformRejected = nil, nil
	if s.Cooldown != nil && s.Cooldown.HasCooldown() && s.Cooldown.Block {
		if candidates, err = s.filterCooldown(candidates, io); err != nil {
			return nil, err
		}
	}

	var selected packages.Interface
	if len(s.platformConstraints) > 0 && !filter.IgnoresAll() {
		warned, seen := map[string]bool{}, map[string]bool{}
		for _, pkg := range candidates {
			if s.satisfiesPlatform(pkg, filter, io, warned, seen) {
				selected = pkg
				break
			}
			s.platformRejected = append(s.platformRejected, pkg)
		}
	} else if len(candidates) > 0 {
		selected = candidates[0]
	}
	if selected == nil {
		return nil, nil
	}
	// A default branch's 9999999-dev alias stands for the branch itself.
	if alias, ok := selected.(*packages.Alias); ok && alias.Version() == version.DefaultBranchAlias {
		return alias.AliasOf(), nil
	}
	return selected, nil
}

// satisfiesPlatform checks a candidate's platform requirements, warning about the first one it misses.
func (s *VersionSelector) satisfiesPlatform(pkg packages.Interface, filter platform.Filter, io *ui.IO, warned, seen map[string]bool) bool {
	ok := true
	for _, link := range pkg.Links(packages.Require) {
		name := link.Target
		if !packages.IsPlatformPackage(name) || filter.IsIgnored(name) {
			continue
		}
		reason := "is missing from your platform"
		if provided, known := s.platformConstraints[name]; known {
			if s.platformMatches(link, provided, filter) {
				continue
			}
			reason = "is not satisfied by your platform"
		}
		isLatest := !seen[pkg.Name()]
		seen[pkg.Name()] = true
		if io != nil && s.warns(pkg) {
			key := pkg.Name() + "/" + name
			verbosity := ui.Verbose
			if !warned[key] {
				verbosity = ui.Normal
			}
			warned[key] = true
			latest := ""
			if isLatest {
				latest = "'s latest version"
			}
			ui.Report(io, verbosity, ui.Warning("<warning>Cannot use "+pkg.PrettyName()+latest+" "+pkg.PrettyVersion()+" as it "+
				link.Description+" "+name+" "+link.PrettyConstraint+" which "+reason+".</>",
				ui.Escape("Skipping "+pkg.PrettyName()+" "+pkg.PrettyVersion()),
				ui.Escape("It "+link.Description+" "+name+" "+link.PrettyConstraint+", which "+reason+".")))
		}
		ok = false
	}
	return ok
}

func (s *VersionSelector) platformMatches(link *packages.Link, provided []version.Constraint, filter platform.Filter) bool {
	for _, constraint := range provided {
		if link.Constraint.Matches(constraint) {
			return true
		}
		if filter.IsList() && filter.IsUpperBoundIgnored(link.Target) &&
			filter.FilterConstraint(link.Target, link.Constraint, true).Matches(constraint) {
			return true
		}
	}
	return false
}

var (
	branchAliasPatch = lazyregexp.New(`^(\d+\.\d+\.\d+)(\.9999999)-dev$`)
	semverExtra      = lazyregexp.New(`^\d+\D?`)
)

// FindRecommendedRequireVersion is the constraint require writes for pkg, such as ^2.1 for 2.1.3.
func (s *VersionSelector) FindRecommendedRequireVersion(pkg packages.Interface) string {
	// ext- packages versioned with PHP get "*", so bumping PHP needs only one requirement changed.
	if strings.HasPrefix(pkg.Name(), "ext-") && s.PHPVersion != "" {
		parts := strings.Split(pkg.Version(), ".")
		if strings.Join(parts[:min(3, len(parts))], ".") == s.PHPVersion {
			return "*"
		}
	}
	if !pkg.IsDev() {
		return transformVersion(pkg.Version(), pkg.PrettyVersion(), pkg.Stability())
	}
	extra, err := packages.BranchAlias(packages.Dump(pkg))
	if err == nil && extra != "" && extra != version.DefaultBranchAlias {
		if replaced := branchAliasPatch.ReplaceAllString(extra, "$1.0"); replaced != extra {
			replaced = strings.ReplaceAll(replaced, ".9999999", ".0")
			return transformVersion(replaced, replaced, "dev")
		}
	}
	return pkg.PrettyVersion()
}

// transformVersion turns 2.1.1 into ^2.1, and 0.3.1 into ^0.3.1, so updates can move through minor versions.
func transformVersion(v, prettyVersion, stability string) string {
	parts := strings.Split(v, ".")
	if len(parts) != 4 || !semverExtra.MatchString(parts[3]) {
		return prettyVersion
	}
	if parts[0] == "0" {
		parts = parts[:3]
	} else {
		parts = parts[:2]
	}
	v = strings.Join(parts, ".")
	if stability != "stable" {
		v += "@" + stability
	}
	return "^" + v
}

// PHPRelease is the probed PHP's major.minor.release, empty when no PHP was found.
func PHPRelease(facts *platform.Facts) string {
	if facts == nil {
		return ""
	}
	versionID := facts.PHPVersionID
	return strconv.FormatInt(versionID/10000, 10) + "." + strconv.FormatInt(versionID/100%100, 10) + "." + strconv.FormatInt(versionID%100, 10)
}

// filterCooldown is filterCooldownCandidates: it drops the candidates still in the cooldown, so the pick
// is a version the solver accepts, warning about each package's newest withheld version.
func (s *VersionSelector) filterCooldown(candidates []packages.Interface, io *ui.IO) ([]packages.Interface, error) {
	now := s.Now
	if now.IsZero() {
		now = time.Now()
	}
	cooldown := s.Cooldown
	seen, accepted := map[string]bool{}, map[string]bool{}
	var result []packages.Interface
	for _, pkg := range candidates {
		// The aliased package decides, as in the pool filter.
		target := pkg
		if alias, ok := pkg.(*packages.Alias); ok {
			target = alias.AliasOf()
		}
		if target.IsDev() || cooldown.CooldownIgnored(target.Name(), target.Version(), policy.OnBlock) {
			result = append(result, pkg)
			accepted[pkg.Name()] = true
			continue
		}
		if err := assertPublishedTime(target, target.Repository()); err != nil {
			return nil, err
		}
		data := target.Data()
		date, source := data.PublishedDate, "published-time"
		if date == nil {
			date, source = data.ReleaseDate, "time"
		}
		if date == nil || !cooldown.WithinCooldown(*date, now) {
			result = append(result, pkg)
			accepted[pkg.Name()] = true
			continue
		}
		s.withheld = append(s.withheld, Withheld{pkg, *date})
		// Ranked below a usable candidate, such as an LTS backport, so withholding it changes nothing.
		if accepted[pkg.Name()] {
			continue
		}
		latest := !seen[pkg.Name()]
		seen[pkg.Name()] = true
		if io == nil || !s.warns(pkg) {
			continue
		}
		reason := &PolicyRemovalReason{Type: RemovedCooldown, PackageName: pkg.Name(), PrettyVersion: pkg.PrettyVersion(),
			Cooldown: &CooldownRemoval{ReleaseDate: *date, AvailableIn: cooldown.TimeUntilAvailable(*date, now, false), Source: source}}
		verbosity := ui.Normal
		if !latest {
			verbosity = ui.Verbose
		}
		io.Notify(verbosity, cooldownCandidateNotice(pkg, latest, reason))
	}
	return result, nil
}

// cooldownCandidateNotice says a version can't be picked yet.
func cooldownCandidateNotice(pkg packages.Interface, latest bool, reason *PolicyRemovalReason) ui.Notice {
	which := ""
	if latest {
		which = "'s latest version"
	}
	composer := "<warning>Cannot use " + pkg.PrettyName() + which + " " + pkg.PrettyVersion() + " as it " + reason.verb(false) + " " + reason.Description() + ".</>"
	return ui.Warning(composer, ui.Escape(pkg.PrettyName()+" "+pkg.PrettyVersion()+" is too new"),
		"It is "+reason.Description()+".")
}
