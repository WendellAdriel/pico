package cli

import (
	"strconv"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/policy"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// Update statuses, as ShowCommand::getUpdateStatus names them in JSON.
const (
	upToDate         = "up-to-date"
	semverSafeUpdate = "semver-safe-update"
	updatePossible   = "update-possible"
	inCooldown       = "cooldown"
)

// withheldRelease is a newer release the cooldown keeps back, and how long until it can be installed.
type withheldRelease struct {
	pkg         packages.Interface
	releaseDate time.Time
	availableIn string
}

var (
	majorTarget   = lazyregexp.New(`^((?:0\.)+)?(\d+)\.`)
	trailingZeros = lazyregexp.New(`(\.0)+$`)
)

// latestSelector is the VersionSelector findLatestPackage asks, over the project's repositories with the
// root's stability rules, created once per run as getRepositorySet does.
func (s *show) latestSelector() (*resolve.VersionSelector, error) {
	if s.selector != nil {
		return s.selector, nil
	}
	root := s.p.Root.Data()
	set := resolve.NewRepositorySet(root.MinimumStability, root.StabilityFlags, nil, nil, nil, nil)
	if err := set.AddRepository(repository.NewComposite(s.p.Repos.Repositories()...)); err != nil {
		return nil, err
	}
	selector, err := resolve.NewVersionSelector(set, s.platformRepo)
	if err != nil {
		return nil, err
	}
	selector.Cooldown = s.cooldown
	s.set, s.selector = set, selector
	return selector, nil
}

// preloadLatest loads the metadata of every package whose latest version show looks up in one go, so the
// lookups that follow read the cache. Composer skips it when the repository cache is not usable.
func (s *show) preloadLatest(pkgs []packages.Interface) error {
	if len(pkgs) == 0 || !s.p.RepoCacheUsable() {
		return nil
	}
	if _, err := s.latestSelector(); err != nil {
		return err
	}
	var names []string
	seen := map[string]bool{}
	for _, pkg := range pkgs {
		if !seen[pkg.Name()] {
			seen[pkg.Name()] = true
			names = append(names, pkg.Name())
		}
	}
	return s.set.PreloadPackages(names)
}

// findLatest is ShowCommand::findLatestPackage: the newest version pkg could update to within the
// --major-only, --minor-only or --patch-only range, and the release the cooldown still withholds, if any.
func (s *show) findLatest(pkg packages.Interface) (packages.Interface, *withheldRelease, error) {
	in := s.c.Input
	selector, err := s.latestSelector()
	if err != nil {
		return nil, nil, err
	}
	name := pkg.Name()
	root := s.p.Root.Data()
	stability := root.MinimumStability
	if root.StabilityFlags != nil {
		if flag, ok := root.StabilityFlags.GetString(name); ok {
			stability = stabilityName(flag)
		}
	}
	bestStability := stability
	if root.PreferStable {
		bestStability = pkg.Stability()
	}

	majorOnly := in.OptionBool("major-only")
	targetVersion := ""
	isDev := strings.HasPrefix(pkg.Version(), "dev-")
	if isDev {
		// A dev branch counts as the newest major version, so a newer commit is no major update.
		if majorOnly {
			return nil, nil, nil
		}
		targetVersion = pkg.Version()
	} else {
		if m := majorTarget.FindStringSubmatch(pkg.Version()); majorOnly && m != nil {
			first, _ := strconv.Atoi(m[2])
			targetVersion = ">=" + m[1] + strconv.Itoa(first+1) + ",<9999999-dev"
		}
		if in.OptionBool("minor-only") {
			targetVersion = "^" + pkg.Version()
		}
		if in.OptionBool("patch-only") {
			trimmed := trailingZeros.ReplaceAllString(pkg.Version(), "")
			parts := 3
			if strings.HasPrefix(trimmed, "0") {
				parts = 4
			}
			for strings.Count(trimmed, ".")+1 < parts {
				trimmed += ".0"
			}
			targetVersion = "~" + trimmed
		}
	}

	selector.ShowWarnings = nil
	if s.c.IO.Verbosity < ui.Verbose {
		// Only a candidate no newer than the installed version explains why nothing newer was found.
		selector.ShowWarnings = func(candidate packages.Interface) bool {
			if strings.HasPrefix(candidate.Version(), "dev-") || isDev {
				return false
			}
			return version.VersionCompare(candidate.Version(), pkg.Version(), "<=")
		}
	}
	candidate, err := selector.FindBestCandidate(name, targetVersion, bestStability, platformFilter(in), 0, s.c.IO)
	if err != nil {
		return nil, nil, err
	}
	latest := unaliased(candidate)
	// Versions exist, but none installs on this platform, so there is nothing to update to.
	if latest == nil && len(selector.PlatformRejected()) > 0 {
		latest = pkg
	}
	if s.cooldown == nil || isDev {
		return latest, nil, nil
	}

	// With prefer-stable, a less stable version is only picked when every stable one was withheld or rejected.
	stabilityFallback := latest != nil && root.PreferStable && packages.Stabilities[latest.Stability()] > packages.Stabilities[pkg.Stability()]
	var candidates []resolve.Withheld
	installedWithheld := false
	for _, w := range selector.Withheld() {
		w.Package = unaliased(w.Package)
		if w.Package.Version() == pkg.Version() {
			installedWithheld = true
		}
		candidates = append(candidates, w)
	}
	// The installed version is in the cooldown itself, so the older releases picked instead are no update.
	if installedWithheld && (latest == nil || stabilityFallback || version.VersionCompare(latest.Version(), pkg.Version(), "<")) {
		latest = pkg
	}
	baseline := pkg
	if latest != nil && version.VersionCompare(latest.Version(), pkg.Version(), ">") {
		baseline = latest
	}
	var withheld *withheldRelease
	for _, w := range candidates {
		// A withheld backport to an older branch is no update.
		if !version.VersionCompare(w.Package.Version(), baseline.Version(), ">") {
			continue
		}
		if withheld == nil || w.ReleaseDate.Before(withheld.releaseDate) {
			withheld = &withheldRelease{pkg: w.Package, releaseDate: w.ReleaseDate}
		}
	}
	if withheld != nil {
		withheld.availableIn = s.cooldown.TimeUntilAvailable(withheld.releaseDate, time.Now(), false)
	}
	return latest, withheld, nil
}

// showCooldown is getCooldownPolicyConfig: the cooldown latest lookups apply, so they match what update
// would install. --cooldown-period simulates an enabled, blocking policy with that period.
func (s *show) showCooldown() (*policy.List, error) {
	config, err := s.p.PolicyConfig(false, false)
	if err != nil {
		return nil, err
	}
	override, given := s.c.Input.Option("cooldown-period").(string)
	if !given {
		if config.Enabled && config.Cooldown.ShouldBlock(policy.ScopeUpdate) {
			return &config.Cooldown, nil
		}
		return nil, nil
	}
	period, err := policy.ParseDuration(override)
	if err != nil {
		return nil, ui.Failure(`Invalid --cooldown-period value "`+override+`", use an integer number of seconds or a duration like "7 days".`,
			"--cooldown-period is not a duration", `Use a number of seconds or a duration like "7 days".`).Err()
	}
	cooldown := config.Cooldown
	cooldown.Block, cooldown.Period = true, period
	if !cooldown.HasCooldown() {
		return nil, nil
	}
	return &cooldown, nil
}

// updateStatus is getUpdateStatus: up to date, an update the installed version's ^ constraint allows, or
// one that may break compatibility.
func updateStatus(latest, pkg packages.Interface) string {
	if fullPrettyVersion(latest) == fullPrettyVersion(pkg) {
		return upToDate
	}
	constraint := pkg.Version()
	if !strings.HasPrefix(constraint, "dev-") {
		constraint = "^" + constraint
	}
	if latest.Version() != "" {
		if ok, err := version.Satisfies(latest.Version(), constraint); err == nil && ok {
			return semverSafeUpdate
		}
	}
	return updatePossible
}

// statusStyle is updateStatusToVersionStyle: the tag a status prints in. A cooldown has none.
func statusStyle(status string) string {
	switch status {
	case upToDate:
		return "info"
	case semverSafeUpdate:
		return "highlight"
	case updatePossible:
		return "comment"
	}
	return ""
}

// statusMark is the symbol a status prints as without colors.
func statusMark(status string) string {
	switch status {
	case upToDate:
		return "="
	case semverSafeUpdate:
		return "!"
	case updatePossible:
		return "~"
	case inCooldown:
		return "c"
	}
	return status
}

func fullPrettyVersion(pkg packages.Interface) string {
	return resolve.FullPrettyVersion(pkg, true, resolve.DisplaySourceRefIfDev)
}

func unaliased(pkg packages.Interface) packages.Interface {
	for {
		alias, ok := pkg.(*packages.Alias)
		if !ok {
			return pkg
		}
		pkg = alias.AliasOf()
	}
}

// stabilityName is the stability whose priority is flag, as array_search finds it.
func stabilityName(flag any) string {
	priority := phpjson.ToInt(flag)
	for _, name := range packages.StabilityNames {
		if int64(packages.Stabilities[name]) == priority {
			return name
		}
	}
	return ""
}
