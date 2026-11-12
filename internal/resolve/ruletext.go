package resolve

import (
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/version"
)

// linkPrettyString is Link::getPrettyString: "source/pkg 1.0 requires target ^2.0".
func linkPrettyString(link *packages.Link, source packages.Interface) string {
	return packages.PrettyString(source) + " " + link.Description + " " + link.Target + " " + link.Constraint.PrettyString()
}

// deduplicateDefaultBranchAlias shows the branch instead of its implicit 9999999-dev alias.
func deduplicateDefaultBranchAlias(pkg packages.Interface) packages.Interface {
	if alias, ok := pkg.(*packages.Alias); ok && alias.PrettyVersion() == version.DefaultBranchAlias {
		return alias.AliasOf()
	}
	return pkg
}

// sourcePackage is getSourcePackage: the package whose require or conflict made the rule.
func (r *Rule) sourcePackage(pool *Pool) packages.Interface {
	switch r.reason {
	case ReasonPackageConflict:
		package1 := deduplicateDefaultBranchAlias(pool.LiteralToPackage(r.literals[0]))
		package2 := deduplicateDefaultBranchAlias(pool.LiteralToPackage(r.literals[1]))
		if r.link.Source == package1.Name() {
			return package1
		}
		return package2
	case ReasonPackageRequires:
		return deduplicateDefaultBranchAlias(pool.LiteralToPackage(r.literals[0]))
	}
	panic("Not implemented")
}

func (r *Rule) isCausedByLock(ctx ProblemContext) bool {
	var target string
	var constraint version.Constraint
	switch r.reason {
	case ReasonPackageRequires:
		target, constraint = r.link.Target, r.link.Constraint
	case ReasonRootRequire:
		target, constraint = r.packageName, r.constraint
	default:
		return false
	}
	locked := ctx.Request.LockedRepository()
	if packages.IsPlatformPackage(target) || locked == nil {
		return false
	}
	lockedPackages, _ := locked.Packages()
	for _, pkg := range lockedPackages {
		if pkg.Name() != target {
			continue
		}
		if ctx.Pool.IsUnacceptableFixedOrLockedPackage(pkg) || !constraint.Matches(version.NewSingle(version.OpEQ, pkg.Version())) {
			return true
		}
		return r.reason == ReasonPackageRequires && !ctx.Request.IsLockedPackage(pkg)
	}
	return false
}

func (r *Rule) formatPackages(ctx ProblemContext, pkgs []packages.Interface, constraint version.Constraint, useRemovedVersionGroup bool) string {
	return PackageList(pkgs, ctx.Verbose, ctx.Pool, constraint, useRemovedVersionGroup)
}

func (r *Rule) literalPackages(pool *Pool, literals []int) []packages.Interface {
	pkgs := make([]packages.Interface, len(literals))
	for i, literal := range literals {
		pkgs[i] = pool.LiteralToPackage(literal)
	}
	return pkgs
}

// PrettyString is Rule::getPrettyString: the rule as a sentence for problem reports.
func (r *Rule) PrettyString(ctx ProblemContext) string {
	pool, literals := ctx.Pool, r.literals
	switch r.reason {
	case ReasonRootRequire:
		pkgs := pool.WhatProvides(r.packageName, r.constraint)
		if len(pkgs) == 0 {
			return "No package found to satisfy root composer.json require " + r.packageName + " " + r.constraint.PrettyString()
		}
		var nonAlias []packages.Interface
		for _, pkg := range pkgs {
			if _, ok := pkg.(*packages.Alias); !ok {
				nonAlias = append(nonAlias, pkg)
			}
		}
		if len(nonAlias) == 1 && ctx.Request.IsLockedPackage(nonAlias[0]) {
			return nonAlias[0].PrettyName() + " is locked to version " + nonAlias[0].PrettyVersion() + " and an update of this package was not requested."
		}
		return "Root composer.json requires " + r.packageName + " " + r.constraint.PrettyString() + " -> satisfiable by " + r.formatPackages(ctx, pkgs, r.constraint, false) + "."

	case ReasonFixed:
		pkg := deduplicateDefaultBranchAlias(r.pkg)
		if ctx.Request.IsLockedPackage(pkg) {
			return pkg.PrettyName() + " is locked to version " + pkg.PrettyVersion() + " and an update of this package was not requested."
		}
		return pkg.PrettyName() + " is present at version " + pkg.PrettyVersion() + " and cannot be modified by Composer"

	case ReasonLockedFilterListRemoved:
		pkg := deduplicateDefaultBranchAlias(r.pkg)
		return pkg.PrettyName() + " " + pkg.PrettyVersion() + " was removed by a dependency policy (e.g. malware) and cannot be installed."

	case ReasonPackageConflict:
		package1 := deduplicateDefaultBranchAlias(pool.LiteralToPackage(literals[0]))
		package2 := deduplicateDefaultBranchAlias(pool.LiteralToPackage(literals[1]))
		conflictTarget := packages.PrettyString(package1)
		if r.link.Source == package1.Name() {
			package1, package2 = package2, package1
			conflictTarget = package1.PrettyName() + " " + r.link.PrettyConstraint
		}
		if r.link.Target != package1.Name() {
			provideType, provided := "", ""
			for _, link := range package1.Links(packages.Provide) {
				if link.Target == r.link.Target {
					provideType, provided = "provides", link.PrettyConstraint
					break
				}
			}
			for _, link := range package1.Links(packages.Replace) {
				if link.Target == r.link.Target {
					provideType, provided = "replaces", link.PrettyConstraint
					break
				}
			}
			if provideType != "" {
				conflictTarget = r.link.Target + " " + r.link.PrettyConstraint + " (" + packages.PrettyString(package1) + " " + provideType + " " + r.link.Target + " " + provided + ")"
			}
		}
		return packages.PrettyString(package2) + " conflicts with " + conflictTarget + "."

	case ReasonPackageRequires:
		source := deduplicateDefaultBranchAlias(pool.LiteralToPackage(literals[0]))
		requires := r.literalPackages(pool, literals[1:])
		text := linkPrettyString(r.link, source)
		if len(requires) > 0 {
			return text + " -> satisfiable by " + r.formatPackages(ctx, requires, r.link.Constraint, false) + "."
		}
		_, reason := missingPackageReason(ctx, r.link.Target, r.link.Constraint)
		return text + " -> " + reason

	case ReasonPackageSameName:
		var names []string
		for _, pkg := range r.literalPackages(pool, literals) {
			if !containsString(names, pkg.Name()) {
				names = append(names, pkg.Name())
			}
		}
		replaced := r.packageName
		if len(names) <= 1 {
			return "You can only install one version of a package, so only one of these can be installed: " + r.formatPackages(ctx, r.literalPackages(pool, literals), nil, true) + "."
		}
		var reason string
		if !containsString(names, replaced) {
			reason = "They " + map[bool]string{true: "both", false: "all"}[len(literals) == 2] + " replace " + replaced + " and thus cannot coexist."
		} else {
			var replacers []string
			for _, name := range names {
				if name != replaced {
					replacers = append(replacers, name)
				}
			}
			if len(replacers) == 1 {
				reason = replacers[0] + " replaces "
			} else {
				reason = "[" + strings.Join(replacers, ", ") + "] replace "
			}
			reason += replaced + " and thus cannot coexist with it."
		}
		var installed, removable []packages.Interface
		for _, literal := range literals {
			if ctx.Installed[abs(literal)] {
				installed = append(installed, pool.LiteralToPackage(literal))
			} else {
				removable = append(removable, pool.LiteralToPackage(literal))
			}
		}
		if len(installed) > 0 && len(removable) > 0 {
			return r.formatPackages(ctx, removable, nil, true) + " cannot be installed as that would require removing " + r.formatPackages(ctx, installed, nil, true) + ". " + reason
		}
		return "Only one of these can be installed: " + r.formatPackages(ctx, r.literalPackages(pool, literals), nil, true) + ". " + reason

	case ReasonLearned:
		var ruleText string
		if len(literals) == 1 {
			ruleText = pool.LiteralToPrettyString(literals[0], ctx.Installed)
		} else {
			var groups orderedMap[[]packages.Interface]
			for _, literal := range literals {
				pkg := pool.LiteralToPackage(literal)
				var group string
				switch {
				case ctx.Installed[pkg.ID()] && literal > 0:
					group = "keep"
				case ctx.Installed[pkg.ID()]:
					group = "remove"
				case literal > 0:
					group = "install"
				default:
					group = "don't install"
				}
				list, _ := groups.get(group)
				groups.set(group, append(list, deduplicateDefaultBranchAlias(pkg)))
			}
			var texts []string
			for _, group := range groups.keyList() {
				pkgs, _ := groups.get(group)
				oneOf := ""
				if len(pkgs) > 1 {
					oneOf = " one of"
				}
				texts = append(texts, group+oneOf+" "+r.formatPackages(ctx, pkgs, nil, false))
			}
			ruleText = strings.Join(texts, " | ")
		}
		return "Conclusion: " + ruleText + " (conflict analysis result)"

	case ReasonPackageAlias:
		alias := pool.LiteralToPackage(literals[0])
		if alias.Version() == version.DefaultBranchAlias {
			return ""
		}
		pkg := deduplicateDefaultBranchAlias(pool.LiteralToPackage(literals[1]))
		return packages.PrettyString(alias) + " is an alias of " + packages.PrettyString(pkg) + " and thus requires it to be installed too."

	case ReasonPackageInverseAlias:
		alias := pool.LiteralToPackage(literals[1])
		if alias.Version() == version.DefaultBranchAlias {
			return ""
		}
		pkg := deduplicateDefaultBranchAlias(pool.LiteralToPackage(literals[0]))
		return packages.PrettyString(alias) + " is an alias of " + packages.PrettyString(pkg) + " and must be installed with it."
	}

	texts := make([]string, len(literals))
	for i, literal := range literals {
		texts[i] = pool.LiteralToPrettyString(literal, ctx.Installed)
	}
	return "(" + strings.Join(texts, "|") + ")"
}
