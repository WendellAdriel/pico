package resolve

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

const loadBatchSize = 50

// IO receives the resolver's messages on stdout (WriteAt) and stderr (WriteErrorAt). A nil IO drops them.
type IO interface {
	WriteAt(v ui.Verbosity, message string)
	WriteErrorAt(v ui.Verbosity, message string)
}

// statusWriter is an IO that can redraw a status line in place, as overwriteError does.
type statusWriter interface {
	StatusErrorAt(v ui.Verbosity, message string)
}

func write(io IO, v ui.Verbosity, message string) {
	if io != nil {
		io.WriteAt(v, message)
	}
}

// emit reports an event to an IO that draws events, or prints its Composer line.
func emit(io IO, e ui.Event) {
	if emitter, ok := io.(interface{ Emit(e ui.Event) }); ok {
		emitter.Emit(e)
		return
	}
	if e.Verbosity == 0 {
		e.Verbosity = ui.Normal
	}
	writeError(io, e.Verbosity, e.Text)
	if e.Detail != "" {
		writeError(io, ui.Normal, e.Detail)
	}
}

func writeError(io IO, v ui.Verbosity, message string) {
	if io != nil {
		io.WriteErrorAt(v, message)
	}
}

// PrePoolCreateEvent is what a pre-pool-create plugin hook sees, at the point Composer dispatches it:
// after loading and temporary constraints, before the pool exists. The hook may replace Packages and
// UnacceptableFixedPackages, and the pool is built from what it leaves.
type PrePoolCreateEvent struct {
	Repositories              []repository.Repository
	Request                   *Request
	AcceptableStabilities     map[string]bool
	StabilityFlags            *phpjson.Array
	RootAliases               []packages.RootAlias
	RootReferences            map[string]string
	Packages                  []packages.Interface
	UnacceptableFixedPackages []packages.Interface
}

// PoolOptions are CreatePool's optional parts.
type PoolOptions struct {
	IO IO
	// PrePoolCreate is the plugin hook point; nil when no plugin listens.
	PrePoolCreate func(event *PrePoolCreateEvent) error
	// Optimizer removes versions that cannot change the result; nil keeps the raw pool.
	Optimizer *PoolOptimizer
	// IgnoredTypes and AllowedTypes filter loaded packages by type; a nil AllowedTypes allows all.
	IgnoredTypes []string
	AllowedTypes []string
	// AdvisoryFilter, FilterListFilter and CooldownFilter drop the versions policies block; nil skips each.
	AdvisoryFilter   *AdvisoryPoolFilter
	FilterListFilter *FilterListPoolFilter
	CooldownFilter   *CooldownPoolFilter
	// VeryVerbose lists the versions the cooldown policy withheld.
	VeryVerbose bool
}

type indexedAlias struct {
	index int
	alias *packages.Alias
}

// poolBuilder is PoolBuilder: it loads the package versions a request can reach, following requires
// from the root requirements and unlocking locked packages as a partial update allows.
type poolBuilder struct {
	set     *RepositorySet
	options PoolOptions

	aliasMap                  map[*packages.Package][]indexedAlias
	packagesToLoad            orderedMap[version.Constraint]
	loadedPackages            orderedMap[version.Constraint]
	loadedPerRepo             map[int]map[string]map[string]bool
	packages                  []packages.Interface // by index; nil once removed
	unacceptableFixedOrLocked []packages.Interface
	updateAllowList           []string
	skippedLoad               orderedMap[[]packages.Interface]
	restrictedPackages        map[string]bool
	pathRepoUnlocked          map[string]bool
	maxExtendedReqs           map[string]bool
	updateAllowWarned         map[string]bool
	repositories              []repository.Repository
	err                       error

	// subsets remembers IsSubsetOf per constraint pair, as many versions repeat the same requirements.
	subsets map[[2]version.Constraint]bool
}

func newPoolBuilder(set *RepositorySet, options PoolOptions) *poolBuilder {
	return &poolBuilder{
		set:               set,
		options:           options,
		aliasMap:          map[*packages.Package][]indexedAlias{},
		loadedPerRepo:     map[int]map[string]map[string]bool{},
		pathRepoUnlocked:  map[string]bool{},
		maxExtendedReqs:   map[string]bool{},
		updateAllowWarned: map[string]bool{},
	}
}

// warn reports Composer's message, with Pico's title and body for a terminal.
func (b *poolBuilder) warn(message, title, body string) {
	if b.options.IO != nil {
		ui.Report(b.options.IO, ui.Normal, ui.Warning("<warning>"+message+"</warning>", ui.Escape(title), ui.Escape(body)))
	}
}

func (b *poolBuilder) buildPool(repositories []repository.Repository, request *Request) (*Pool, error) {
	start := time.Now()
	b.repositories = repositories
	if restricted, ok := request.RestrictedPackages(); ok {
		b.restrictedPackages = map[string]bool{}
		for _, name := range restricted {
			b.restrictedPackages[name] = true
		}
	}
	if len(request.UpdateAllowList()) > 0 {
		b.updateAllowList = request.UpdateAllowList()
		if err := b.warnAboutNonMatchingUpdateAllowList(request); err != nil {
			return nil, err
		}
		lockedPackages, err := request.LockedRepository().Packages()
		if err != nil {
			return nil, err
		}
		for _, locked := range lockedPackages {
			if request.IsInUpdateAllowList(locked.Name()) {
				continue
			}
			b.appendSkipped(locked.Name(), locked)
			for _, link := range locked.Links(packages.Replace) {
				b.appendSkipped(link.Target, locked)
			}
			if data := locked.Data(); data.DistType != nil && *data.DistType == "path" && symlinked(data) {
				b.pathRepoUnlocked[locked.Name()] = true
				continue
			}
			request.LockPackage(locked)
		}
	}

	for _, pkg := range request.FixedOrLockedPackages() {
		b.loadedPackages.set(pkg.Name(), &version.MatchAll{})
		for _, link := range pkg.Links(packages.Replace) {
			b.loadedPackages.set(link.Target, &version.MatchAll{})
		}
		switch pkg.Repository().(type) {
		case *repository.RootPackage, *repository.Platform:
			b.loadPackage(request, pkg, false)
			continue
		}
		if packages.IsPackageAcceptable(b.set.acceptable, b.set.stabilityFlags, pkg.Names(true), pkg.Stability()) {
			b.loadPackage(request, pkg, false)
		} else {
			b.unacceptableFixedOrLocked = append(b.unacceptableFixedOrLocked, pkg)
		}
	}

	for _, require := range request.Requires() {
		if b.loadedPackages.has(require.Name) {
			continue
		}
		b.packagesToLoad.set(require.Name, require.Constraint)
		b.maxExtendedReqs[require.Name] = true
	}
	for _, name := range b.packagesToLoad.keyList() {
		if b.loadedPackages.has(name) {
			b.packagesToLoad.delete(name)
		}
	}
	for b.packagesToLoad.len() > 0 && b.err == nil {
		b.loadPackagesMarkedForLoading(request)
	}
	if b.err != nil {
		return nil, b.err
	}

	if b.set.temporaryConstraints.len() > 0 {
		b.applyTemporaryConstraints()
	}

	pkgs := b.loadedList()
	if b.options.PrePoolCreate != nil {
		event := &PrePoolCreateEvent{
			Repositories:              repositories,
			Request:                   request,
			AcceptableStabilities:     b.set.acceptable,
			StabilityFlags:            b.set.stabilityFlags,
			RootAliases:               b.set.rootAliasList(),
			RootReferences:            b.set.rootReferences,
			Packages:                  pkgs,
			UnacceptableFixedPackages: b.unacceptableFixedOrLocked,
		}
		if err := b.options.PrePoolCreate(event); err != nil {
			return nil, err
		}
		pkgs, b.unacceptableFixedOrLocked = event.Packages, event.UnacceptableFixedPackages
	}
	pool := NewPool(pkgs, b.unacceptableFixedOrLocked)
	writeError(b.options.IO, ui.Debug, "Built pool in "+phpjson.FormatFloatString(time.Since(start).Seconds())+"s")
	pool, err := b.runPolicyFilters(pool, repositories, request)
	if err != nil {
		return nil, err
	}
	if b.options.Optimizer != nil {
		pool = b.runOptimizer(request, pool)
	}
	return pool, nil
}

func symlinked(p *packages.Package) bool {
	if p.TransportOptions == nil {
		return true
	}
	value, ok := p.TransportOptions.GetString("symlink")
	return !ok || value != false
}

func (b *poolBuilder) appendSkipped(name string, pkg packages.Interface) {
	list, _ := b.skippedLoad.get(name)
	b.skippedLoad.set(name, append(list, pkg))
}

func (b *poolBuilder) loadedList() []packages.Interface {
	var pkgs []packages.Interface
	for _, pkg := range b.packages {
		if pkg != nil {
			pkgs = append(pkgs, pkg)
		}
	}
	return pkgs
}

// applyTemporaryConstraints drops a package and its aliases when none of their versions matches the
// temporary constraint (update --with) on one of the package's names.
func (b *poolBuilder) applyTemporaryConstraints() {
	snapshot := slices.Clone(b.packages)
	for i, pkg := range snapshot {
		if pkg == nil {
			continue
		}
		if _, ok := pkg.(*packages.Alias); ok {
			continue
		}
		for _, name := range pkg.Names(true) {
			constraint, ok := b.set.temporaryConstraints.get(name)
			if !ok {
				continue
			}
			group := []indexedAlias{}
			indexes := []int{i}
			for _, alias := range b.aliasMap[pkg.Data()] {
				group = append(group, alias)
				indexes = append(indexes, alias.index)
			}
			found := version.Match(constraint, version.OpEQ, pkg.Version())
			for _, alias := range group {
				if version.Match(constraint, version.OpEQ, alias.alias.Version()) {
					found = true
				}
			}
			if !found {
				for _, index := range indexes {
					b.packages[index] = nil
				}
			}
		}
	}
}

func (b *poolBuilder) markPackageNameForLoading(request *Request, name string, constraint version.Constraint) {
	if packages.IsPlatformPackage(name) || b.maxExtendedReqs[name] {
		return
	}
	if rootConstraint, ok := request.Require(name); ok && !b.isSubsetOf(constraint, rootConstraint) {
		constraint = rootConstraint
	}
	loaded, isLoaded := b.loadedPackages.get(name)
	if !isLoaded {
		if pending, ok := b.packagesToLoad.get(name); ok {
			if b.isSubsetOf(constraint, pending) {
				return
			}
			constraint = version.CompactConstraint(version.Create([]version.Constraint{pending, constraint}, false))
		}
		b.packagesToLoad.set(name, constraint)
		return
	}
	if b.isSubsetOf(constraint, loaded) {
		return
	}
	b.packagesToLoad.set(name, version.CompactConstraint(version.Create([]version.Constraint{loaded, constraint}, false)))
	b.loadedPackages.delete(name)
}

func (b *poolBuilder) isSubsetOf(candidate, constraint version.Constraint) bool {
	key := [2]version.Constraint{candidate, constraint}
	if subset, ok := b.subsets[key]; ok {
		return subset
	}
	if b.subsets == nil {
		b.subsets = map[[2]version.Constraint]bool{}
	}
	subset := version.IsSubsetOf(candidate, constraint)
	b.subsets[key] = subset
	return subset
}

type batch = orderedMap[version.Constraint]

func chunk(names []string, from *orderedMap[version.Constraint]) []*batch {
	var batches []*batch
	for i := 0; i < len(names); i += loadBatchSize {
		current := &batch{}
		for _, name := range names[i:min(i+loadBatchSize, len(names))] {
			constraint, _ := from.get(name)
			current.set(name, constraint)
		}
		batches = append(batches, current)
	}
	return batches
}

func (b *poolBuilder) loadPackagesMarkedForLoading(request *Request) {
	for _, name := range b.packagesToLoad.keyList() {
		constraint, _ := b.packagesToLoad.get(name)
		if b.restrictedPackages != nil && !b.restrictedPackages[name] {
			b.packagesToLoad.delete(name)
			continue
		}
		b.loadedPackages.set(name, constraint)
	}
	toLoad := b.packagesToLoad
	batches := chunk(toLoad.keyList(), &toLoad)
	b.packagesToLoad = orderedMap[version.Constraint]{}

	for repoIndex, repo := range b.repositories {
		if _, ok := repo.(*repository.Platform); ok {
			continue
		}
		if lock, ok := repo.(*repository.Lock); ok && lock == request.LockedRepository() {
			continue
		}
		if len(batches) == 0 {
			break
		}
		namesFound := false
		for _, current := range batches {
			wanted := make([]repository.Wanted, 0, current.len())
			for _, name := range current.keyList() {
				constraint, _ := current.get(name)
				wanted = append(wanted, repository.Wanted{Name: name, Constraint: constraint})
			}
			result, err := repo.LoadPackages(repository.LoadRequest{
				Names:         wanted,
				Acceptable:    b.set.acceptable,
				Flags:         b.set.stabilityFlags,
				AlreadyLoaded: b.loadedPerRepo[repoIndex],
				Prefetch:      b.restrictedPackages == nil,
			})
			if err != nil {
				b.err = err
				return
			}
			for _, name := range result.NamesFound {
				current.delete(name)
				namesFound = true
			}
			for _, pkg := range result.Packages {
				if b.loadedPerRepo[repoIndex] == nil {
					b.loadedPerRepo[repoIndex] = map[string]map[string]bool{}
				}
				if b.loadedPerRepo[repoIndex][pkg.Name()] == nil {
					b.loadedPerRepo[repoIndex][pkg.Name()] = map[string]bool{}
				}
				b.loadedPerRepo[repoIndex][pkg.Name()][pkg.Version()] = true
				packageType := pkg.Data().PackageType()
				if slices.Contains(b.options.IgnoredTypes, packageType) || (b.options.AllowedTypes != nil && !slices.Contains(b.options.AllowedTypes, packageType)) {
					continue
				}
				b.loadPackage(request, pkg, !b.pathRepoUnlocked[pkg.Name()])
			}
		}
		// A repository that found nothing leaves the batches as they were.
		if !namesFound {
			continue
		}
		remaining := &batch{}
		for _, current := range batches {
			for _, name := range current.keyList() {
				constraint, _ := current.get(name)
				remaining.set(name, constraint)
			}
		}
		batches = chunk(remaining.keyList(), remaining)
	}
}

func (b *poolBuilder) addLoaded(pkg packages.Interface) int {
	index := len(b.packages)
	b.packages = append(b.packages, pkg)
	if alias, ok := pkg.(*packages.Alias); ok {
		b.aliasMap[alias.AliasOf()] = append(b.aliasMap[alias.AliasOf()], indexedAlias{index, alias})
	}
	return index
}

func (b *poolBuilder) loadPackage(request *Request, pkg packages.Interface, propagateUpdate bool) {
	b.addLoaded(pkg)
	name := pkg.Name()
	if reference, ok := b.set.rootReferences[name]; ok && !request.IsLockedPackage(pkg) && !request.IsFixedPackage(pkg) {
		pkg.Data().SetSourceDistReferences(reference)
	}
	if propagateUpdate || b.pathRepoUnlocked[name] {
		if alias, ok := b.set.rootAliases[name][pkg.Version()]; ok {
			rootAlias := packages.NewAlias(pkg.Data(), alias.aliasNormalized, alias.alias)
			rootAlias.RootPackageAlias = true
			b.addLoaded(rootAlias)
		}
	}

	for _, link := range pkg.Links(packages.Require) {
		require := link.Target
		if !b.skippedLoad.has(require) {
			b.markPackageNameForLoading(request, require, link.Constraint)
			continue
		}
		if propagateUpdate && request.UpdateAllowTransitiveDependencies() {
			skippedRootRequires := b.skippedRootRequires(request, require)
			if request.UpdateAllowTransitiveRootDependencies() || len(skippedRootRequires) == 0 {
				b.unlockPackage(request, require)
				b.markPackageNameForLoading(request, require, link.Constraint)
			} else {
				b.warnRootRequires(skippedRootRequires)
			}
		} else if b.pathRepoUnlocked[require] && !b.loadedPackages.has(require) {
			b.markPackageNameForLoading(request, require, link.Constraint)
		}
	}

	if propagateUpdate && request.UpdateAllowTransitiveDependencies() {
		for _, link := range pkg.Links(packages.Replace) {
			replace := link.Target
			if !b.loadedPackages.has(replace) || !b.skippedLoad.has(replace) {
				continue
			}
			skippedRootRequires := b.skippedRootRequires(request, replace)
			if request.UpdateAllowTransitiveRootDependencies() || len(skippedRootRequires) == 0 {
				b.unlockPackage(request, replace)
				b.markPackageNameForLoadingIfRequired(request, replace)
			} else {
				b.warnRootRequires(skippedRootRequires)
			}
		}
	}
}

func (b *poolBuilder) warnRootRequires(rootRequires []string) {
	for _, rootRequire := range rootRequires {
		if !b.updateAllowWarned[rootRequire] {
			b.updateAllowWarned[rootRequire] = true
			b.warn("Dependency "+rootRequire+" is also a root requirement. Package has not been listed as an update argument, so keeping locked at old version. Use --with-all-dependencies (-W) to include root dependencies.",
				rootRequire+" stays at its locked version",
				ui.ManifestName()+" requires it too, and it isn't in the list to update. Add -W to update it with the rest.")
		}
	}
}

func isRootRequire(request *Request, name string) bool {
	_, ok := request.Require(name)
	return ok
}

func (b *poolBuilder) skippedRootRequires(request *Request, name string) []string {
	skipped, ok := b.skippedLoad.get(name)
	if !ok {
		return nil
	}
	var matches []string
	if isRootRequire(request, name) {
		for _, pkg := range skipped {
			if name != pkg.Name() {
				matches = append(matches, pkg.Name()+" (via replace of "+name+")")
			} else {
				matches = append(matches, pkg.Name())
			}
		}
		return matches
	}
	for _, pkg := range skipped {
		if isRootRequire(request, pkg.Name()) {
			matches = append(matches, pkg.Name())
		}
		for _, link := range pkg.Links(packages.Replace) {
			if isRootRequire(request, link.Target) {
				if name != pkg.Name() {
					matches = append(matches, pkg.Name()+" (via replace of "+name+")")
				} else {
					matches = append(matches, pkg.Name())
				}
				break
			}
		}
	}
	return matches
}

func (b *poolBuilder) warnAboutNonMatchingUpdateAllowList(request *Request) error {
	if request.LockedRepository() == nil {
		return fmt.Errorf("No lock repo present and yet a partial update was requested.")
	}
	lockedPackages, err := request.LockedRepository().Packages()
	if err != nil {
		return err
	}
patterns:
	for _, pattern := range b.updateAllowList {
		matchedPlatformPackage := false
		pattern := pattern
		matcher := packages.NameToRegexp(pattern)
		for _, pkg := range lockedPackages {
			if matcher.MatchString(pkg.Name()) {
				continue patterns
			}
		}
		for _, require := range request.Requires() {
			if matcher.MatchString(require.Name) {
				if packages.IsPlatformPackage(require.Name) {
					matchedPlatformPackage = true
					continue
				}
				continue patterns
			}
		}
		switch {
		case matchedPlatformPackage:
			b.warn(`Pattern "`+pattern+`" listed for update matches platform packages, but these cannot be updated by Composer.`,
				pattern+" only matches platform packages", "PHP and its extensions come from your system, so Pico can't update them.")
		case strings.Contains(pattern, "*"):
			b.warn(`Pattern "`+pattern+`" listed for update does not match any locked packages.`,
				pattern+" matches no locked package", "Nothing in "+ui.LockName()+" has a matching name, so there's nothing to update for it.")
		default:
			b.warn(`Package "`+pattern+`" listed for update is not locked.`,
				pattern+" isn't in "+ui.LockName(), "There's nothing to update for it.")
		}
	}
	return nil
}

func (b *poolBuilder) unlockPackage(request *Request, name string) {
	skipped, _ := b.skippedLoad.get(name)
	for _, pkg := range skipped {
		replacerName := pkg.Name()
		if replacerName == name || !b.skippedLoad.has(replacerName) {
			continue
		}
		if !request.UpdateAllowTransitiveRootDependencies() && (isRootRequire(request, name) || isRootRequire(request, replacerName)) {
			continue
		}
		b.unlockPackage(request, replacerName)
		if isRootRequire(request, replacerName) {
			b.markPackageNameForLoading(request, replacerName, &version.MatchAll{})
			continue
		}
		for _, loaded := range b.loadedList() {
			if link, ok := loaded.Links(packages.Require).Get(replacerName); ok {
				b.markPackageNameForLoading(request, replacerName, link.Constraint)
			}
		}
	}

	if b.pathRepoUnlocked[name] {
		for index, pkg := range slices.Clone(b.packages) {
			if pkg != nil && pkg.Name() == name {
				b.removeLoadedPackage(pkg, index)
			}
		}
	}
	b.skippedLoad.delete(name)
	b.loadedPackages.delete(name)
	delete(b.maxExtendedReqs, name)
	delete(b.pathRepoUnlocked, name)

	for _, locked := range request.LockedPackages() {
		if _, ok := locked.(*packages.Alias); ok || locked.Name() != name {
			continue
		}
		index := slices.Index(b.packages, locked)
		if index < 0 {
			continue
		}
		request.UnlockPackage(locked)
		b.removeLoadedPackage(locked, index)
		for _, other := range request.FixedOrLockedPackages() {
			if other == locked || !b.skippedLoad.has(other.Name()) {
				continue
			}
			requires := other.Links(packages.Require)
			if link, ok := requires.Get(locked.Name()); ok {
				b.markPackageNameForLoading(request, locked.Name(), link.Constraint)
			}
			for _, replace := range locked.Links(packages.Replace) {
				if _, ok := requires.Get(replace.Target); ok && b.skippedLoad.has(replace.Target) {
					b.unlockPackage(request, replace.Target)
					b.markPackageNameForLoading(request, replace.Target, replace.Constraint)
				}
			}
		}
	}
}

func (b *poolBuilder) markPackageNameForLoadingIfRequired(request *Request, name string) {
	if constraint, ok := request.Require(name); ok {
		b.markPackageNameForLoading(request, name, constraint)
	}
	for _, pkg := range b.loadedList() {
		for _, link := range pkg.Links(packages.Require) {
			if link.Target == name {
				b.markPackageNameForLoading(request, link.Target, link.Constraint)
			}
		}
	}
}

func (b *poolBuilder) removeLoadedPackage(pkg packages.Interface, index int) {
	// array_search returns false for a repository outside the set, which PHP uses as key 0.
	repoIndex := max(0, slices.IndexFunc(b.repositories, func(r repository.Repository) bool {
		return packages.Repository(r) == pkg.Repository()
	}))
	if loaded := b.loadedPerRepo[repoIndex][pkg.Name()]; loaded != nil {
		delete(loaded, pkg.Version())
	}
	b.packages[index] = nil
	data, isPackage := pkg.(*packages.Package)
	if !isPackage {
		return
	}
	for _, alias := range b.aliasMap[data] {
		if loaded := b.loadedPerRepo[repoIndex][alias.alias.Name()]; loaded != nil {
			delete(loaded, alias.alias.Version())
		}
		b.packages[alias.index] = nil
	}
	delete(b.aliasMap, data)
}

func (b *poolBuilder) runOptimizer(request *Request, pool *Pool) *Pool {
	writeError(b.options.IO, ui.Debug, "Running pool optimizer.")
	before := time.Now()
	total := pool.Count()
	optimized := b.options.Optimizer.Optimize(request, pool)
	filtered := total - optimized.Count()
	if filtered == 0 {
		return optimized
	}
	write(b.options.IO, ui.VeryVerbose, fmt.Sprintf("Pool optimizer completed in %.3f seconds", time.Since(before).Seconds()))
	write(b.options.IO, ui.VeryVerbose, fmt.Sprintf("<info>Found %s package versions referenced in your dependency graph. %s (%d%%) were optimized away.</info>", numberFormat(total), numberFormat(filtered), phpRound(100/float64(total)*float64(filtered))))
	return optimized
}

func (s *RepositorySet) rootAliasList() []packages.RootAlias {
	var aliases []packages.RootAlias
	for name, versions := range s.rootAliases {
		for v, alias := range versions {
			aliases = append(aliases, packages.RootAlias{Package: name, Version: v, Alias: alias.alias, AliasNormalized: alias.aliasNormalized})
		}
	}
	return aliases
}

// numberFormat is PHP's number_format for an integer: thousands split by commas.
func numberFormat(n int) string {
	digits := strconv.Itoa(n)
	var b strings.Builder
	for i, digit := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(digit)
	}
	return b.String()
}

func phpRound(value float64) int { return int(math.Round(value)) }
