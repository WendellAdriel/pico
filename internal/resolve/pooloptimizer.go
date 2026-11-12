package resolve

import (
	"slices"
	"strconv"
	"strings"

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
	for _, pkg := range pool.Packages() {
		for _, link := range pkg.Links(packages.Require) {
			extractConstraints(&o.requireConstraints, link.Target, link.Constraint)
		}
		for _, link := range pkg.Links(packages.Conflict) {
			extractConstraints(&o.conflictConstraints, link.Target, link.Constraint)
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
	return newPool(kept, pool.UnacceptableFixedOrLockedPackages(), removed, o.removedVersionsByPackage)
}

// nested is identicalDefinitionsPerPackage: name, then group hash, then dependency hash, to package IDs.
type nested = orderedMap[*orderedMap[*orderedMap[[]int]]]

func (o *PoolOptimizer) optimizeByIdenticalDependencies(pool *Pool) {
	var definitions nested
	for _, pkg := range pool.Packages() {
		if o.irremovable[pkg.ID()] {
			continue
		}
		o.markForRemoval(pkg.ID())
		dependencyHash := dependencyHash(pkg)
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
				byGroup := getOrCreate(&definitions, name)
				byDependencies := getOrCreate(byGroup, groupHash)
				ids, _ := byDependencies.get(dependencyHash)
				byDependencies.set(dependencyHash, append(ids, pkg.ID()))
			}
		}
	}

	for _, name := range definitions.keyList() {
		byGroup, _ := definitions.get(name)
		for _, groupHash := range byGroup.keyList() {
			byDependencies, _ := byGroup.get(groupHash)
			for _, dependencyHash := range byDependencies.keyList() {
				ids, _ := byDependencies.get(dependencyHash)
				versions := groupVersions(pool, ids)
				if len(ids) == 1 {
					o.keepInGroup(pool.PackageByID(ids[0]), name, versions)
					continue
				}
				for _, literal := range o.policy.SelectPreferredPackages(pool, ids, "") {
					o.keepInGroup(pool.LiteralToPackage(literal), name, versions)
				}
			}
		}
	}
}

func getOrCreate[V any](m *orderedMap[*orderedMap[V]], key string) *orderedMap[V] {
	if inner, ok := m.get(key); ok {
		return inner
	}
	inner := &orderedMap[V]{}
	m.set(key, inner)
	return inner
}

func dependencyHash(pkg packages.Interface) string {
	var hash strings.Builder
	for _, section := range [][2]string{{"requires", packages.Require}, {"conflicts", packages.Conflict}, {"replaces", packages.Replace}, {"provides", packages.Provide}} {
		links := pkg.Links(section[1])
		if len(links) == 0 {
			continue
		}
		hash.WriteString(section[0] + ":")
		byTarget := map[string]string{}
		for _, link := range links {
			byTarget[link.Target] = link.Constraint.String()
		}
		targets := make([]string, 0, len(byTarget))
		for target := range byTarget {
			targets = append(targets, target)
		}
		slices.Sort(targets)
		for _, target := range targets {
			hash.WriteString(target + "@" + byTarget[target])
		}
	}
	return hash.String()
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
	if !slices.Contains(pkg.Names(false), name) {
		return
	}
	recorded := o.removedVersionsByPackage[pkg]
	if recorded == nil {
		recorded = &versionMap{}
		o.removedVersionsByPackage[pkg] = recorded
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
	for _, locked := range request.LockedPackages() {
		if !slices.ContainsFunc(locked.Names(false), o.requireConstraints.has) {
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
