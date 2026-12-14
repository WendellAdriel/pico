package resolve

import (
	"crypto/sha256"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/version"
)

type constraintsByString = orderedMap[version.Constraint]

// PoolOptimizer removes package versions that cannot change the solver's result: versions with the
// same dependencies as a preferred one, and versions a locked package's requirements rule out.
type PoolOptimizer struct {
	policy                   Policy
	irremovable              map[int]bool
	requireConstraints       orderedMap[*constraintsByString]
	conflictConstraints      orderedMap[*constraintsByString]
	toRemove                 map[int]bool
	aliasesPerPackage        map[int][]*packages.Alias
	removedVersionsByPackage map[packages.Interface]*versionMap
	// ownsRemoved marks the removed version maps that are not shared with a group, so can take merges.
	ownsRemoved map[packages.Interface]bool
}

// NewPoolOptimizer builds an optimizer that keeps the versions the policy prefers.
func NewPoolOptimizer(policy Policy) *PoolOptimizer {
	return &PoolOptimizer{policy: policy}
}

// Optimize returns a new pool without the removable versions.
func (o *PoolOptimizer) Optimize(request *Request, pool *Pool) *Pool {
	o.irremovable = map[int]bool{}
	o.requireConstraints = orderedMap[*constraintsByString]{}
	o.conflictConstraints = orderedMap[*constraintsByString]{}
	o.toRemove = map[int]bool{}
	o.aliasesPerPackage = map[int][]*packages.Alias{}
	o.removedVersionsByPackage = map[packages.Interface]*versionMap{}
	o.ownsRemoved = map[packages.Interface]bool{}

	o.prepare(request, pool)
	o.optimizeByIdenticalDependencies(pool)
	o.optimizeImpossiblePackagesAway(request, pool)
	return o.applyRemovals(pool)
}

func (o *PoolOptimizer) prepare(request *Request, pool *Pool) {
	var groups orderedMap[[]version.Constraint]
	for _, pkg := range request.FixedOrLockedPackages() {
		group, _ := groups.get(pkg.Name())
		groups.set(pkg.Name(), append(group, version.NewSingle(version.OpEQ, pkg.Version())))
	}
	for _, require := range request.Requires() {
		extractConstraints(&o.requireConstraints, require.Name, require.Constraint)
	}
	// Parsed constraints are shared, so most links repeat a target and constraint already extracted.
	type extracted struct {
		conflict   bool
		target     string
		constraint version.Constraint
	}
	seen := map[extracted]bool{}
	for _, pkg := range pool.Packages() {
		for _, link := range pkg.Links(packages.Require) {
			if key := (extracted{false, link.Target, link.Constraint}); !seen[key] {
				seen[key] = true
				extractConstraints(&o.requireConstraints, link.Target, link.Constraint)
			}
		}
		for _, link := range pkg.Links(packages.Conflict) {
			if key := (extracted{true, link.Target, link.Constraint}); !seen[key] {
				seen[key] = true
				extractConstraints(&o.conflictConstraints, link.Target, link.Constraint)
			}
		}
		if alias, ok := pkg.(*packages.Alias); ok {
			o.aliasesPerPackage[alias.AliasOf().ID()] = append(o.aliasesPerPackage[alias.AliasOf().ID()], alias)
		}
	}
	irremovableConstraints := map[string]version.Constraint{}
	for _, name := range groups.keyList() {
		constraints, _ := groups.get(name)
		if len(constraints) == 1 {
			irremovableConstraints[name] = constraints[0]
		} else {
			irremovableConstraints[name] = version.NewMulti(constraints, false)
		}
	}
	if len(irremovableConstraints) == 0 {
		return
	}
	for _, pkg := range pool.Packages() {
		constraint, ok := irremovableConstraints[pkg.Name()]
		if ok && version.Match(constraint, version.OpEQ, pkg.Version()) {
			o.markIrremovable(pkg)
		}
	}
}

func (o *PoolOptimizer) markIrremovable(pkg packages.Interface) {
	o.irremovable[pkg.ID()] = true
	if alias, ok := pkg.(*packages.Alias); ok {
		o.markIrremovable(alias.AliasOf())
	}
	for _, alias := range o.aliasesPerPackage[pkg.ID()] {
		o.irremovable[alias.ID()] = true
	}
}

func (o *PoolOptimizer) applyRemovals(pool *Pool) *Pool {
	var kept []packages.Interface
	removed := map[string]*versionMap{}
	for _, pkg := range pool.Packages() {
		if !o.toRemove[pkg.ID()] {
			kept = append(kept, pkg)
			continue
		}
		if removed[pkg.Name()] == nil {
			removed[pkg.Name()] = &versionMap{}
		}
		removed[pkg.Name()].set(pkg.Version(), pkg.PrettyVersion())
	}
	optimized := newPool(kept, pool.UnacceptableFixedOrLockedPackages(), removed, o.removedVersionsByPackage)
	optimized.policyRemoved = pool.policyRemoved
	return optimized
}

func (o *PoolOptimizer) optimizeByIdenticalDependencies(pool *Pool) {
	all := pool.Packages()
	groups := o.dependencyGroups(all)
	// Composer's identicalDefinitionsPerPackage files each package by name, group hash and dependency
	// hash, each level in first-seen order; the jobs keep that order.
	type groupKey struct{ name, hash string }
	type jobKey struct {
		group        int
		dependencies [sha256.Size]byte
	}
	var names []string
	nameGroups := map[string][]int{}
	groupIndex := map[groupKey]int{}
	var groupJobs [][]int
	jobIndex := map[jobKey]int{}
	var filed []preferenceJob
	for i, pkg := range all {
		if o.irremovable[pkg.ID()] {
			continue
		}
		o.markForRemoval(pkg.ID())
		for _, g := range groups[i].groups {
			group, ok := groupIndex[groupKey{g.name, g.hash}]
			if !ok {
				if _, known := nameGroups[g.name]; !known {
					names = append(names, g.name)
				}
				group = len(groupJobs)
				groupIndex[groupKey{g.name, g.hash}] = group
				nameGroups[g.name] = append(nameGroups[g.name], group)
				groupJobs = append(groupJobs, nil)
			}
			key := jobKey{group, groups[i].dependencyHash}
			job, ok := jobIndex[key]
			if !ok {
				job = len(filed)
				jobIndex[key] = job
				groupJobs[group] = append(groupJobs[group], job)
				filed = append(filed, preferenceJob{name: g.name})
			}
			filed[job].ids = append(filed[job].ids, pkg.ID())
		}
	}
	jobs := make([]preferenceJob, 0, len(filed))
	for _, name := range names {
		for _, group := range nameGroups[name] {
			for _, job := range groupJobs[group] {
				jobs = append(jobs, filed[job])
			}
		}
	}
	o.selectPreferred(pool, jobs)
	for _, job := range jobs {
		for _, id := range job.keep {
			o.keepInGroup(pool.PackageByID(id), job.name, job.versions)
		}
	}
}

// preferenceJob is one group of packages with identical dependencies: the versions it covers and the
// package IDs the policy keeps, best first.
type preferenceJob struct {
	name     string
	ids      []int
	versions *versionMap
	keep     []int
}

// selectPreferred fills in each job's versions and kept packages. Jobs only read the pool, so with
// Composer's default policy they run in parallel, each worker with its own policy caches.
func (o *PoolOptimizer) selectPreferred(pool *Pool, jobs []preferenceJob) {
	run := func(policy Policy, job *preferenceJob) {
		job.versions = groupVersions(pool, job.ids)
		if len(job.ids) == 1 {
			job.keep = job.ids
			return
		}
		for _, literal := range policy.SelectPreferredPackages(pool, job.ids, "") {
			job.keep = append(job.keep, pool.LiteralToPackage(literal).ID())
		}
	}
	defaultPolicy, ok := o.policy.(*DefaultPolicy)
	workers := min(runtime.GOMAXPROCS(0), max(1, len(jobs)/64))
	if !ok || workers == 1 {
		for i := range jobs {
			run(o.policy, &jobs[i])
		}
		return
	}
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			policy := defaultPolicy.fresh()
			for i := w; i < len(jobs); i += workers {
				run(policy, &jobs[i])
			}
		}()
	}
	wg.Wait()
}

// packageGroups is where optimizeByIdenticalDependencies files one package: its dependency hash and the
// name and group hash of each group it joins, in order.
type packageGroups struct {
	dependencyHash [sha256.Size]byte
	groups         []struct{ name, hash string }
}

// dependencyGroups works out each removable package's groups. The work only reads the pool and the
// collected constraints, so it runs in parallel; the caller files the results in pool order.
func (o *PoolOptimizer) dependencyGroups(all []packages.Interface) []packageGroups {
	result := make([]packageGroups, len(all))
	workers := min(runtime.GOMAXPROCS(0), max(1, len(all)/256))
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := w; i < len(all); i += workers {
				if !o.irremovable[all[i].ID()] {
					result[i] = o.packageGroups(all[i])
				}
			}
		}()
	}
	wg.Wait()
	return result
}

func (o *PoolOptimizer) packageGroups(pkg packages.Interface) packageGroups {
	result := packageGroups{dependencyHash: dependencyHash(pkg)}
	var replaceHashParts []string
	for _, link := range pkg.Links(packages.Replace) {
		if version.Match(link.Constraint, version.OpEQ, pkg.Version()) {
			replaceHashParts = append(replaceHashParts, "require:"+link.Constraint.String())
		}
	}
	for _, name := range pkg.Names(false) {
		requires, ok := o.requireConstraints.get(name)
		if !ok {
			continue
		}
		invariantParts := slices.Clone(replaceHashParts)
		if conflicts, ok := o.conflictConstraints.get(name); ok {
			for _, key := range conflicts.keyList() {
				conflict, _ := conflicts.get(key)
				if version.Match(conflict, version.OpEQ, pkg.Version()) {
					invariantParts = append(invariantParts, "conflict:"+conflict.String())
				}
			}
		}
		invariantHash := strings.Join(invariantParts, "")
		addedToInvariantGroup := false
		for _, key := range requires.keyList() {
			require, _ := requires.get(key)
			var groupHash string
			if version.Match(require, version.OpEQ, pkg.Version()) {
				groupHash = "require:" + require.String() + invariantHash
			} else {
				if addedToInvariantGroup || invariantHash == "" {
					continue
				}
				addedToInvariantGroup = true
				groupHash = invariantHash
			}
			result.groups = append(result.groups, struct{ name, hash string }{name, groupHash})
		}
	}
	return result
}

func getOrCreate[V any](m *orderedMap[*orderedMap[V]], key string) *orderedMap[V] {
	if inner, ok := m.get(key); ok {
		return inner
	}
	inner := &orderedMap[V]{}
	m.set(key, inner)
	return inner
}

// dependencyHash is calculateDependencyHash, digested: each section's targets in order with their
// constraints, the last link to a target winning.
func dependencyHash(pkg packages.Interface) [sha256.Size]byte {
	hash := make([]byte, 0, 512)
	for _, section := range [][2]string{{"requires", packages.Require}, {"conflicts", packages.Conflict}, {"replaces", packages.Replace}, {"provides", packages.Provide}} {
		links := pkg.Links(section[1])
		if len(links) == 0 {
			continue
		}
		hash = append(hash, section[0]...)
		hash = append(hash, ':')
		byTarget := func(a, b *packages.Link) int { return strings.Compare(a.Target, b.Target) }
		sorted := links
		if !slices.IsSortedFunc(links, byTarget) {
			sorted = slices.Clone(links)
			slices.SortStableFunc(sorted, byTarget)
		}
		for i, link := range sorted {
			if i+1 < len(sorted) && sorted[i+1].Target == link.Target {
				continue
			}
			hash = append(hash, link.Target...)
			hash = append(hash, '@')
			hash = append(hash, link.Constraint.String()...)
		}
	}
	return sha256.Sum256(hash)
}

func (o *PoolOptimizer) markForRemoval(id int) {
	if o.irremovable[id] {
		panic("Attempted removing a package which was previously marked irremovable")
	}
	o.toRemove[id] = true
}

func (o *PoolOptimizer) keepInGroup(pkg packages.Interface, name string, versions *versionMap) {
	o.recordRemovedVersions(pkg, name, versions)
	if !o.toRemove[pkg.ID()] {
		return
	}
	delete(o.toRemove, pkg.ID())
	if alias, ok := pkg.(*packages.Alias); ok {
		aliasOf := alias.AliasOf()
		delete(o.toRemove, aliasOf.ID())
		o.recordRemovedVersions(aliasOf, name, versions)
		pkg = aliasOf
	}
	for _, alias := range o.aliasesPerPackage[pkg.ID()] {
		delete(o.toRemove, alias.ID())
		o.recordRemovedVersions(alias, name, versions)
	}
}

func groupVersions(pool *Pool, ids []int) *versionMap {
	versions := &versionMap{}
	for _, id := range ids {
		pkg := pool.PackageByID(id)
		if alias, ok := pkg.(*packages.Alias); ok && alias.PrettyVersion() == version.DefaultBranchAlias {
			pkg = alias.AliasOf()
		}
		versions.set(pkg.Version(), pkg.PrettyVersion())
	}
	return versions
}

func (o *PoolOptimizer) recordRemovedVersions(pkg packages.Interface, name string, versions *versionMap) {
	if pkg.Name() != name && !slices.Contains(pkg.Names(false), name) {
		return
	}
	recorded := o.removedVersionsByPackage[pkg]
	if recorded == nil {
		// As with Composer's array assignment, the group's map is shared until another group merges in.
		o.removedVersionsByPackage[pkg] = versions
		return
	}
	if !o.ownsRemoved[pkg] {
		shared := recorded
		recorded = &versionMap{}
		for _, v := range shared.keyList() {
			pretty, _ := shared.get(v)
			recorded.set(v, pretty)
		}
		o.removedVersionsByPackage[pkg] = recorded
		o.ownsRemoved[pkg] = true
	}
	for _, v := range versions.keyList() {
		pretty, _ := versions.get(v)
		recorded.set(v, pretty)
	}
}

func (o *PoolOptimizer) optimizeImpossiblePackagesAway(request *Request, pool *Pool) {
	if len(request.LockedPackages()) == 0 {
		return
	}
	index := map[string]*orderedMap[packages.Interface]{}
	for _, pkg := range pool.Packages() {
		id := pkg.ID()
		if o.irremovable[id] || len(o.aliasesPerPackage[id]) > 0 {
			continue
		}
		if _, ok := pkg.(*packages.Alias); ok {
			continue
		}
		if request.IsFixedPackage(pkg) || request.IsLockedPackage(pkg) {
			continue
		}
		if index[pkg.Name()] == nil {
			index[pkg.Name()] = &orderedMap[packages.Interface]{}
		}
		index[pkg.Name()].set(strconv.Itoa(id), pkg)
	}
	// Only a locked package required by root, directly or through other such locked packages, is sure
	// to stay installed; the update may remove the others, so their requirements do not apply.
	required := requiredPackageNames(request)
	for _, locked := range request.LockedPackages() {
		if !slices.ContainsFunc(locked.Names(false), func(name string) bool { return required[name] }) {
			continue
		}
		for _, link := range locked.Links(packages.Require) {
			candidates := index[link.Target]
			if candidates == nil {
				continue
			}
			for _, key := range candidates.keyList() {
				candidate, _ := candidates.get(key)
				if !version.Match(link.Constraint, version.OpEQ, candidate.Version()) {
					o.markForRemoval(candidate.ID())
					candidates.delete(key)
				}
			}
		}
	}
}

// requiredPackageNames is getRequiredPackageNames: the names root requires, directly or through the
// requirements of the locked packages it requires. Packages being updated are not followed, as the
// update may pick a version with other requirements.
func requiredPackageNames(request *Request) map[string]bool {
	lockedPerName := map[string][]packages.Interface{}
	for _, locked := range request.LockedPackages() {
		for _, name := range locked.Names(false) {
			lockedPerName[name] = append(lockedPerName[name], locked)
		}
	}
	required := map[string]bool{}
	var names []string
	for _, require := range request.Requires() {
		names = append(names, require.Name)
	}
	for len(names) > 0 {
		name := names[len(names)-1]
		names = names[:len(names)-1]
		if required[name] {
			continue
		}
		required[name] = true
		for _, locked := range lockedPerName[name] {
			for _, link := range locked.Links(packages.Require) {
				names = append(names, link.Target)
			}
		}
	}
	return required
}

func extractConstraints(target *orderedMap[*constraintsByString], name string, constraint version.Constraint) {
	byString := getOrCreate(target, name)
	for _, expanded := range expandDisjunctive(constraint) {
		byString.set(expanded.String(), expanded)
	}
}

func expandDisjunctive(constraint version.Constraint) []version.Constraint {
	constraint = version.CompactConstraint(constraint)
	if multi, ok := constraint.(*version.Multi); ok && multi.IsDisjunctive() {
		return multi.Constraints()
	}
	return []version.Constraint{constraint}
}
