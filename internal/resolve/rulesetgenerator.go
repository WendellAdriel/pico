package resolve

import (
	"fmt"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/platform"
)

// ruleSetGenerator turns a request and a pool into rules: each package's requirements, conflicts and
// aliases, one version per name, and the request's requirements and fixed packages.
type ruleSetGenerator struct {
	pool        *Pool
	filter      platform.Filter
	rules       *RuleSet
	added       map[int]bool
	addedList   []packages.Interface
	addedByName orderedMap[[]packages.Interface]
}

func generateRules(pool *Pool, request *Request, filter platform.Filter) (*RuleSet, error) {
	g := &ruleSetGenerator{pool: pool, filter: filter, rules: newRuleSet(), added: map[int]bool{}}
	if err := g.addRulesForRequest(request); err != nil {
		return nil, err
	}
	g.addRulesForRootAliases()
	g.addConflictRules()
	return g.rules, nil
}

func (g *ruleSetGenerator) addRule(ruleType RuleType, rule *Rule) {
	if rule != nil {
		g.rules.add(rule, ruleType)
	}
}

func requireRule(pkg packages.Interface, providers []packages.Interface, reason RuleReason) *Rule {
	literals := make([]int, 0, len(providers)+1)
	literals = append(literals, -pkg.ID())
	for _, provider := range providers {
		if provider == pkg {
			return nil
		}
		literals = append(literals, provider.ID())
	}
	return newGenericRule(literals, reason)
}

func installOneOfRule(pkgs []packages.Interface, reason RuleReason) *Rule {
	literals := make([]int, len(pkgs))
	for i, pkg := range pkgs {
		literals[i] = pkg.ID()
	}
	return newGenericRule(literals, reason)
}

func (g *ruleSetGenerator) addRulesForPackage(start packages.Interface) {
	queue := []packages.Interface{start}
	for len(queue) > 0 {
		pkg := queue[0]
		queue = queue[1:]
		if g.added[pkg.ID()] {
			continue
		}
		g.added[pkg.ID()] = true
		g.addedList = append(g.addedList, pkg)

		if alias, ok := pkg.(*packages.Alias); ok {
			aliasOf := alias.AliasOf()
			queue = append(queue, aliasOf)
			if rule := requireRule(alias, []packages.Interface{aliasOf}, ReasonPackageAlias); rule != nil {
				rule.pkg = alias
				g.addRule(TypePackage, rule)
			}
			if rule := requireRule(aliasOf, []packages.Interface{alias}, ReasonPackageInverseAlias); rule != nil {
				rule.pkg = aliasOf
				g.addRule(TypePackage, rule)
			}
			if !alias.HasSelfVersionRequires {
				continue
			}
		} else {
			for _, name := range pkg.Names(false) {
				list, _ := g.addedByName.get(name)
				g.addedByName.set(name, append(list, pkg))
			}
		}

		for _, link := range pkg.Links(packages.Require) {
			if g.filter.IsIgnored(link.Target) {
				continue
			}
			possible := g.pool.WhatProvides(link.Target, g.filter.FilterConstraint(link.Target, link.Constraint, true))
			if rule := requireRule(pkg, possible, ReasonPackageRequires); rule != nil {
				rule.link = link
				g.addRule(TypePackage, rule)
			}
			queue = append(queue, possible...)
		}
	}
}

func (g *ruleSetGenerator) addConflictRules() {
	for _, pkg := range g.addedList {
		for _, link := range pkg.Links(packages.Conflict) {
			if !g.addedByName.has(link.Target) {
				continue
			}
			if g.filter.IsIgnored(link.Target) {
				continue
			}
			for _, conflict := range g.pool.WhatProvides(link.Target, g.filter.FilterConstraint(link.Target, link.Constraint, false)) {
				if _, isAlias := conflict.(*packages.Alias); isAlias && conflict.Name() != link.Target {
					continue
				}
				if pkg == conflict {
					continue
				}
				rule := newRule2Literals(-pkg.ID(), -conflict.ID(), ReasonPackageConflict)
				rule.link = link
				g.addRule(TypePackage, rule)
			}
		}
	}
	for _, name := range g.addedByName.keyList() {
		pkgs, _ := g.addedByName.get(name)
		if len(pkgs) < 2 {
			continue
		}
		literals := make([]int, len(pkgs))
		for i, pkg := range pkgs {
			literals[i] = -pkg.ID()
		}
		var rule *Rule
		if len(literals) == 2 {
			rule = newRule2Literals(literals[0], literals[1], ReasonPackageSameName)
		} else {
			rule = newMultiConflictRule(literals, ReasonPackageSameName)
		}
		rule.packageName = name
		g.addRule(TypePackage, rule)
	}
}

func (g *ruleSetGenerator) addRulesForRequest(request *Request) error {
	for _, pkg := range request.FixedPackages() {
		// The package keeps the ID of an earlier pool, so the removal itself tells a locked package a
		// filter list dropped; the solver reports it.
		if request.IsLockedPackage(pkg) {
			if removal := g.pool.PolicyRemovalReason(pkg.Name(), pkg.Version()); removal != nil && removal.Type == RemovedFilterList {
				continue
			}
		}
		if pkg.ID() == -1 {
			if g.pool.IsUnacceptableFixedOrLockedPackage(pkg) {
				continue
			}
			return fmt.Errorf("Fixed package %s was not added to solver pool.", packages.PrettyString(pkg))
		}
		g.addRulesForPackage(pkg)
		rule := installOneOfRule([]packages.Interface{pkg}, ReasonFixed)
		rule.pkg = pkg
		g.addRule(TypeRequest, rule)
	}
	for _, require := range request.Requires() {
		if g.filter.IsIgnored(require.Name) {
			continue
		}
		constraint := g.filter.FilterConstraint(require.Name, require.Constraint, true)
		pkgs := g.pool.WhatProvides(require.Name, constraint)
		if len(pkgs) == 0 {
			continue
		}
		for _, pkg := range pkgs {
			g.addRulesForPackage(pkg)
		}
		rule := installOneOfRule(pkgs, ReasonRootRequire)
		rule.packageName, rule.constraint = require.Name, constraint
		g.addRule(TypeRequest, rule)
	}
	return nil
}

func (g *ruleSetGenerator) addRulesForRootAliases() {
	for _, pkg := range g.pool.Packages() {
		alias, ok := pkg.(*packages.Alias)
		if !ok || g.added[pkg.ID()] {
			continue
		}
		if alias.RootPackageAlias || g.added[alias.AliasOf().ID()] {
			g.addRulesForPackage(pkg)
		}
	}
}
