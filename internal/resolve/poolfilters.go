package resolve

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/advisory"
	"github.com/WendellAdriel/pico/internal/filterlist"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/policy"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// AdvisoryPoolFilter is SecurityAdvisoryPoolFilter: it drops abandoned versions and versions with
// security advisories, as the advisories and abandoned policies block them.
type AdvisoryPoolFilter struct {
	Config policy.Config
	IO     IO
}

func (f *AdvisoryPoolFilter) filter(pool *Pool, repositories []repository.Repository, request *Request) (*Pool, error) {
	advisories, abandoned := f.Config.Advisories, f.Config.Abandoned
	if !advisories.Block {
		return pool, nil
	}
	var wanted []packages.Interface
	for _, pkg := range pool.Packages() {
		target := advisoryTarget(pkg)
		if target.Data().Kind != packages.KindRoot && !packages.IsPlatformPackage(target.Name()) && !request.IsLockedPackage(target) {
			wanted = append(wanted, target)
		}
	}
	providers := make([]any, len(repositories))
	for i, repo := range repositories {
		providers[i] = repo
	}
	ignore, ignoredSeverities := advisories.IgnoreListFor(policy.OnBlock), advisories.IgnoreSeverityFor(policy.OnBlock)
	ignoreUnreachable := f.Config.IgnoreUnreachable.Update
	all, unreachable, err := advisory.Matching(providers, wanted, true, ignoreUnreachable)
	if err != nil {
		return nil, err
	}
	if advisory.NeedsCompleteLoad(all, ignore, ignoredSeverities) {
		if all, unreachable, err = advisory.Matching(providers, wanted, false, ignoreUnreachable); err != nil {
			return nil, err
		}
	}
	if ignoreUnreachable && len(unreachable) > 0 {
		reportUnreachableNotice(f.IO, "<warning>Security advisory data could not be fetched from some repositories (ignored per policy.ignore-unreachable); matches may be incomplete:</warning>",
			"Some advisories couldn't be fetched", "policy.ignore-unreachable let the update go on, so it may miss advisories from:", unreachable)
	}
	active, _ := advisory.Process(all, ignore, ignoredSeverities)
	ignoreAbandoned := abandoned.FlatIgnoreFor(policy.OnBlock)
	removals := pool.policyRemoved.clone()
	var kept []packages.Interface
	for _, pkg := range pool.Packages() {
		if abandoned.Block && len(advisory.FilterAbandoned([]packages.Interface{pkg}, ignoreAbandoned)) > 0 {
			removals.record(pkg, &PolicyRemovalReason{Type: RemovedAbandoned, PackageName: pkg.Name(), PrettyVersion: pkg.PrettyVersion()})
			continue
		}
		if matching := matchingAdvisories(pkg, active); len(matching) > 0 {
			removals.record(pkg, &PolicyRemovalReason{Type: RemovedAdvisories, PackageName: pkg.Name(), PrettyVersion: pkg.PrettyVersion(), Advisories: matching})
			continue
		}
		kept = append(kept, pkg)
	}
	return pool.withPolicyRemovals(kept, removals), nil
}

func matchingAdvisories(pkg packages.Interface, active advisory.ByPackage) []*advisory.Advisory {
	pkg = advisoryTarget(pkg)
	if advisory.IsUnversionedBranch(pkg.Version()) {
		return nil
	}
	var matching []*advisory.Advisory
	for _, name := range pkg.Names(false) {
		for _, a := range active.Get(name) {
			if version.Match(a.Affected, version.OpEQ, pkg.Version()) {
				matching = append(matching, a)
			}
		}
	}
	return matching
}

// advisoryTarget is the aliased package of a root alias, which is not an actual version.
func advisoryTarget(pkg packages.Interface) packages.Interface {
	if alias, ok := pkg.(*packages.Alias); ok && alias.RootPackageAlias {
		return alias.AliasOf()
	}
	return pkg
}

// FilterListPoolFilter is FilterListPoolFilter: it drops the versions the blocking filter lists name.
type FilterListPoolFilter struct {
	Config       policy.Config
	BlockScope   string
	Repositories []repository.Repository
	Downloader   filterlist.Downloader
	Context      context.Context
	IO           IO
}

func (f *FilterListPoolFilter) filter(pool *Pool, request *Request) (*Pool, error) {
	// During an update, locked packages are about to be installed, so the install scope lists apply to them.
	checkLocked := f.BlockScope == policy.ScopeUpdate
	scopeLists := listNames(f.Config.ActiveBlockFilterLists(f.BlockScope))
	var installLists []string
	if checkLocked {
		installLists = listNames(f.Config.ActiveBlockFilterLists(policy.ScopeInstall))
	}
	union := slices.Clone(scopeLists)
	for _, name := range installLists {
		if !slices.Contains(union, name) {
			union = append(union, name)
		}
	}
	if len(union) == 0 {
		return pool, nil
	}
	// Transport errors are ignored only when every scope involved opts in.
	ignoreUnreachable := f.Config.IgnoreUnreachable.ForBlockScope(f.BlockScope)
	if checkLocked {
		ignoreUnreachable = ignoreUnreachable && f.Config.IgnoreUnreachable.ForBlockScope(policy.ScopeInstall)
	}
	providers := make([]any, len(f.Repositories))
	for i, repo := range f.Repositories {
		providers[i] = repo
	}
	ctx := f.Context
	if ctx == nil {
		ctx = context.Background()
	}
	set, err := filterlist.NewProviderSet(ctx, f.Config, providers, f.Downloader)
	if err != nil {
		return nil, err
	}
	var filterable []packages.Interface
	for _, pkg := range pool.Packages() {
		if isFilterable(pkg) {
			filterable = append(filterable, pkg)
		}
	}
	all, unreachable, err := filterlist.Collect(filterable, set, union, ignoreUnreachable)
	if err != nil {
		return nil, err
	}
	if len(unreachable) > 0 {
		reportUnreachableNotice(f.IO, "<warning>Filter list data could not be fetched from some sources (ignored per policy.ignore-unreachable); matches may be incomplete:</warning>",
			"Some filter lists couldn't be fetched", "policy.ignore-unreachable let the run go on, so it may miss entries from:", unreachable)
	}
	if len(all) == 0 {
		return pool, nil
	}
	scopeMap := all.OnlyLists(scopeLists)
	var installMap filterlist.Map
	locked := map[[2]string]bool{}
	if checkLocked {
		installMap = all.OnlyLists(installLists)
		if repo := request.LockedRepository(); repo != nil {
			lockedPackages, err := repo.Packages()
			if err != nil {
				return nil, err
			}
			for _, pkg := range lockedPackages {
				locked[[2]string{pkg.Name(), pkg.Version()}] = true
			}
		}
	}
	removals := pool.policyRemoved.clone()
	var kept []packages.Interface
	for _, pkg := range pool.Packages() {
		if !isFilterable(pkg) {
			kept = append(kept, pkg)
			continue
		}
		var matching []*filterlist.Entry
		if checkLocked && (request.IsLockedPackage(pkg) || locked[[2]string{pkg.Name(), pkg.Version()}]) {
			matching = filterlist.MatchingBlockEntries(pkg, installMap, f.Config, policy.ScopeInstall)
		} else {
			matching = filterlist.MatchingBlockEntries(pkg, scopeMap, f.Config, f.BlockScope)
		}
		if len(matching) > 0 {
			removals.record(pkg, &PolicyRemovalReason{Type: RemovedFilterList, PackageName: pkg.Name(), PrettyVersion: pkg.PrettyVersion(), FilterEntries: matching})
			continue
		}
		kept = append(kept, pkg)
	}
	return pool.withPolicyRemovals(kept, removals), nil
}

// reportUnreachableNotice reports the sources a policy skipped, listing each under the message.
func reportUnreachableNotice(io IO, composer, title, body string, unreachable []string) {
	if io == nil {
		return
	}
	lines := []string{composer}
	for _, message := range unreachable {
		lines = append(lines, "  - "+message)
	}
	ui.Report(io, ui.Normal, ui.Warning(strings.Join(lines, "\n"), title, append([]string{body}, unreachable...)...))
}

func listNames(lists []policy.List) []string {
	names := make([]string, len(lists))
	for i, list := range lists {
		names[i] = list.Name
	}
	return names
}

func isFilterable(pkg packages.Interface) bool {
	return pkg.Data().Kind != packages.KindRoot && !packages.IsPlatformPackage(pkg.Name())
}

// CooldownPoolFilter is CooldownPoolFilter: it withholds versions published within the cooldown period.
type CooldownPoolFilter struct {
	Config policy.List
	// Now is the time the period counts back from; zero means the current time.
	Now time.Time

	// unverified lists, by repository name, the versions only the package-supplied time dates.
	unverified orderedMap[[]string]
}

// cooldownRepository is a repository that may require publication times, as Composer repositories do.
type cooldownRepository interface {
	RequiresPublishedTime() bool
}

func (f *CooldownPoolFilter) filter(pool *Pool, request *Request) (*Pool, error) {
	if !f.Config.HasCooldown() || !f.Config.Block {
		return pool, nil
	}
	now := f.Now
	if now.IsZero() {
		now = time.Now()
	}
	f.unverified = orderedMap[[]string]{}
	removals := pool.policyRemoved.clone()
	var kept []packages.Interface
	for _, pkg := range pool.Packages() {
		// An alias shares the release date of the package it aliases but reports its own stability, so
		// the aliased package decides for both.
		target := pkg
		alias, isAlias := pkg.(*packages.Alias)
		if isAlias {
			target = alias.AliasOf()
		}
		data := target.Data()
		if data.Kind == packages.KindRoot || packages.IsPlatformPackage(target.Name()) ||
			request.IsLockedPackage(pkg) || request.IsLockedPackage(target) || target.IsDev() ||
			f.Config.CooldownIgnored(target.Name(), target.Version(), policy.OnBlock) {
			kept = append(kept, pkg)
			continue
		}
		repo := target.Repository()
		if err := assertPublishedTime(target, repo); err != nil {
			return nil, err
		}
		if data.PublishedDate == nil && !isAlias && repo != nil {
			versions, _ := f.unverified.get(repo.Name())
			f.unverified.set(repo.Name(), append(versions, pkg.Data().PrettyName()+" ("+pkg.PrettyVersion()+")"))
		}
		date := data.PublishedDate
		if date == nil {
			date = data.ReleaseDate
		}
		// A version without a date can't be verified, so it stays.
		if date == nil || !f.Config.WithinCooldown(*date, now) {
			kept = append(kept, pkg)
			continue
		}
		source := "time"
		if data.PublishedDate != nil {
			source = "published-time"
		}
		removals.record(pkg, &PolicyRemovalReason{
			Type: RemovedCooldown, PackageName: pkg.Name(), PrettyVersion: pkg.PrettyVersion(),
			Cooldown: &CooldownRemoval{ReleaseDate: *date, AvailableIn: f.Config.TimeUntilAvailable(*date, now, false), Source: source},
		})
	}
	return pool.withPolicyRemovals(kept, removals), nil
}

// assertPublishedTime is assertPublishedTimeProvided: a Composer repository has to vouch for the date.
func assertPublishedTime(pkg packages.Interface, repo packages.Repository) error {
	data := pkg.Data()
	if data.PublishedDate != nil {
		return nil
	}
	composer, ok := repo.(cooldownRepository)
	if !ok || !composer.RequiresPublishedTime() {
		return nil
	}
	return fmt.Errorf(`%s %s from %s has no published-time, so the cooldown policy configured in "policy.cooldown" cannot tell whether it is new or old. Make sure the repository provides publication times (run "composer clear-cache" if it only recently started to), or set "require-published-time": false on that repository to fall back to the package-supplied "time" field, which offers weaker protection.`,
		data.PrettyName(), pkg.PrettyVersion(), repo.Name())
}

// runPolicyFilters runs the advisory, filter list and cooldown filters before the optimizer, so the
// optimizer can't keep only versions a policy then removes.
func (b *poolBuilder) runPolicyFilters(pool *Pool, repositories []repository.Repository, request *Request) (*Pool, error) {
	var err error
	if f := b.options.AdvisoryFilter; f != nil {
		writeError(b.options.IO, ui.Debug, "Running security advisory pool filter.")
		if pool, err = b.timedFilter(pool, "Security advisory pool filter", "were filtered away.", func(p *Pool) (*Pool, error) { return f.filter(p, repositories, request) }); err != nil {
			return nil, err
		}
	}
	if f := b.options.FilterListFilter; f != nil {
		writeError(b.options.IO, ui.Debug, "Running filter list pool filter.")
		if pool, err = b.timedFilter(pool, "Filter list pool filter", "were filtered away by dependency policies.", func(p *Pool) (*Pool, error) { return f.filter(p, request) }); err != nil {
			return nil, err
		}
	}
	if f := b.options.CooldownFilter; f != nil {
		writeError(b.options.IO, ui.Debug, "Running cooldown pool filter.")
		return b.runCooldownFilter(pool, request, f)
	}
	return pool, nil
}

func (b *poolBuilder) timedFilter(pool *Pool, name, filteredAway string, run func(*Pool) (*Pool, error)) (*Pool, error) {
	before := time.Now()
	total := pool.Count()
	filteredPool, err := run(pool)
	if err != nil {
		return nil, err
	}
	filtered := total - filteredPool.Count()
	if filtered == 0 {
		return filteredPool, nil
	}
	write(b.options.IO, ui.VeryVerbose, fmt.Sprintf("%s completed in %.3f seconds", name, time.Since(before).Seconds()))
	write(b.options.IO, ui.VeryVerbose, fmt.Sprintf("<info>Found %s package versions referenced in your dependency graph. %s (%d%%) %s</info>", numberFormat(total), numberFormat(filtered), phpRound(100/float64(total)*float64(filtered)), filteredAway))
	return filteredPool, nil
}

func (b *poolBuilder) runCooldownFilter(pool *Pool, request *Request, f *CooldownPoolFilter) (*Pool, error) {
	before := time.Now()
	total := pool.Count()
	filteredPool, err := f.filter(pool, request)
	if err != nil {
		return nil, err
	}
	veryVerbose := b.options.VeryVerbose
	listHint := " (run with -vv to list them)."
	if veryVerbose {
		listHint = ":"
	}
	for _, repoName := range f.unverified.keyList() {
		versions, _ := f.unverified.get(repoName)
		composerLines := []string{fmt.Sprintf("<warning>The publication date of %d package version(s) from %s could not be verified, the cooldown policy relied on the time field set by the package authors%s</warning>", len(versions), repoName, listHint)}
		body := []string{fmt.Sprintf("%s gives no published-time for %d version(s), so the cooldown check used the time field the package authors set.", repoName, len(versions))}
		if veryVerbose {
			for _, v := range versions {
				composerLines = append(composerLines, "  - "+v)
			}
			body = append(body, versions...)
		} else {
			body = append(body, "Run with -vv to list them.")
		}
		b.report(strings.Join(composerLines, "\n"), "Publication dates not verified", body)
	}
	filtered := total - filteredPool.Count()
	if filtered == 0 {
		return filteredPool, nil
	}
	write(b.options.IO, ui.VeryVerbose, fmt.Sprintf("Cooldown pool filter completed in %.3f seconds", time.Since(before).Seconds()))
	composerLines := []string{fmt.Sprintf("<warning>%d package version(s) withheld by the cooldown policy%s</warning>", filtered, listHint)}
	body := []string{fmt.Sprintf("%d version(s) are newer than policy.cooldown allows, so this run can't pick them.", filtered)}
	if veryVerbose && filteredPool.policyRemoved != nil {
		// Withheld versions are also recorded under replaced names, so each package is listed once.
		for _, name := range filteredPool.policyRemoved.names {
			versions := filteredPool.policyRemoved.versions[name]
			for _, v := range versions.keyList() {
				reason, _ := versions.get(v)
				if reason.Cooldown == nil || reason.PackageName != name {
					continue
				}
				line := fmt.Sprintf("%s (%s) published %s, available in %s", name, reason.PrettyVersion, packages.FormatDate(reason.Cooldown.ReleaseDate), reason.Cooldown.AvailableIn)
				composerLines = append(composerLines, "  - "+line)
				body = append(body, line)
			}
		}
	} else if !veryVerbose {
		body = append(body, "Run with -vv to list them.")
	}
	b.report(strings.Join(composerLines, "\n"), "Versions held back by the cooldown", body)
	return filteredPool, nil
}

func (b *poolBuilder) report(composer, title string, body []string) {
	if b.options.IO != nil {
		ui.Report(b.options.IO, ui.Normal, ui.Warning(composer, title, body...))
	}
}
