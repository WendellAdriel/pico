package resolve

import (
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpsort"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// tryFacts collects what the problems point to, so the card's Try section names only steps that help.
type tryFacts struct {
	lock, typo, constraint bool
	platform               []string
	stability              []string
	// require holds a constraint that fits for each root requirement that blocks a package.
	require orderedMap[string]
}

// explain words the problem's rules as plain sentences, in the order Composer prints them.
func (p *Problem) explain(ctx ProblemContext, facts *tryFacts) []string {
	reasons := p.Rules()
	phpsort.Usort(reasons, func(a, b *Rule) int {
		if priorityA, priorityB := rulePriority(a), rulePriority(b); priorityA != priorityB {
			return priorityB - priorityA
		}
		return packages.CompareStrings(sortableString(ctx.Pool, a), sortableString(ctx.Pool, b))
	})
	// Requirements that differ only in the source's version share one line, as Composer merges them.
	var order []string
	templates := map[string]*orderedMap[*versionMap]{}
	for _, rule := range reasons {
		line := rule.explain(ctx, facts)
		if line == "" {
			continue
		}
		if rule.reason == ReasonPackageRequires {
			source := rule.sourcePackage(ctx.Pool)
			if suffix, ok := strings.CutPrefix(line, packages.PrettyString(source)+" "); ok {
				if templates[suffix] == nil {
					templates[suffix] = &orderedMap[*versionMap]{}
					order = append(order, "\x00"+suffix)
				}
				normalized, err := version.Normalize(source.PrettyVersion())
				if err != nil {
					normalized = source.PrettyVersion()
				}
				getOrCreate(templates[suffix], source.PrettyName()).set(normalized, source.PrettyVersion())
				continue
			}
		}
		order = append(order, line)
	}
	var lines []string
	for _, entry := range order {
		suffix, isTemplate := strings.CutPrefix(entry, "\x00")
		if !isTemplate {
			lines = appendUnique(lines, entry)
			continue
		}
		byName := templates[suffix]
		for _, name := range byName.keyList() {
			versionsMap, _ := byName.get(name)
			versions := sortedVersionValues(versionsMap)
			if !ctx.Verbose {
				versions = condenseVersionList(versionsMap, versions, 1, 16)
			}
			versionText := " " + firstOr(versions)
			if len(versions) > 1 {
				versionText = "[" + strings.Join(versions, ", ") + "]"
			}
			lines = appendUnique(lines, name+versionText+" "+suffix)
		}
	}
	return lines
}

func (r *Rule) explain(ctx ProblemContext, facts *tryFacts) string {
	pool := ctx.Pool
	switch r.reason {
	case ReasonRootRequire:
		wanted := ui.ManifestName() + " requires " + r.packageName + " " + r.constraint.PrettyString()
		pkgs := pool.WhatProvides(r.packageName, r.constraint)
		if len(pkgs) == 0 {
			return wanted + ", but " + missingExplain(ctx, r.packageName, r.constraint, facts)
		}
		var nonAlias []packages.Interface
		for _, pkg := range pkgs {
			if _, ok := pkg.(*packages.Alias); !ok {
				nonAlias = append(nonAlias, pkg)
			}
		}
		if len(nonAlias) == 1 && ctx.Request.IsLockedPackage(nonAlias[0]) {
			return lockedSentence(nonAlias[0])
		}
		return wanted + ", which " + r.formatPackages(ctx, pkgs, r.constraint, false) + " fits."

	case ReasonFixed:
		pkg := deduplicateDefaultBranchAlias(r.pkg)
		if ctx.Request.IsLockedPackage(pkg) {
			return lockedSentence(pkg)
		}
		return pkg.PrettyName() + " " + pkg.PrettyVersion() + " is installed, and Pico can't change it."

	case ReasonLockedFilterListRemoved:
		pkg := deduplicateDefaultBranchAlias(r.pkg)
		return "A dependency policy removed " + pkg.PrettyName() + " " + pkg.PrettyVersion() + ", for example as malware."

	case ReasonPackageRequires:
		source := deduplicateDefaultBranchAlias(pool.LiteralToPackage(r.literals[0]))
		wanted := packages.PrettyString(source) + " " + needsVerb(r.link.Description) + " " + r.link.Target + " " + r.link.Constraint.PrettyString()
		if requires := r.literalPackages(pool, r.literals[1:]); len(requires) > 0 {
			return wanted + ", which " + r.formatPackages(ctx, requires, r.link.Constraint, false) + " fits."
		}
		return wanted + ", but " + missingExplain(ctx, r.link.Target, r.link.Constraint, facts)

	case ReasonLearned:
		text := strings.TrimSuffix(strings.TrimPrefix(r.PrettyString(ctx), "Conclusion: "), " (conflict analysis result)")
		return "So Pico must " + text + "."
	}
	return r.PrettyString(ctx)
}

func appendUnique(list []string, value string) []string {
	if slices.Contains(list, value) {
		return list
	}
	return append(list, value)
}

func lockedSentence(pkg packages.Interface) string {
	return pkg.PrettyName() + " is locked at " + pkg.PrettyVersion() + ", and this update leaves it alone."
}

// needsVerb words a link's description, such as "requires" or "requires (for development)".
func needsVerb(description string) string {
	return strings.Replace(description, "requires", "needs", 1)
}

// missingExplain is why nothing satisfies name at constraint, as a clause that ends the sentence.
func missingExplain(ctx ProblemContext, name string, constraint version.Constraint, facts *tryFacts) string {
	pool, set := ctx.Pool, ctx.RepositorySet
	lower := strings.ToLower(name)
	if packages.IsPlatformPackage(name) {
		facts.platform = appendUnique(facts.platform, name)
		v, present := platformPackageVersion(pool, name)
		switch {
		case strings.HasPrefix(lower, "php"):
			if !present {
				return name + " is turned off in the platform config."
			}
			if name == "php" {
				return "this PHP is " + v + "."
			}
			return "this " + name + " is " + v + "."
		case strings.HasPrefix(lower, "ext-"):
			if present {
				return "the installed " + name[4:] + " extension is " + v + "."
			}
			return "the " + name[4:] + " extension isn't installed or enabled."
		case lower == "hhvm":
			return "HHVM isn't on this machine or doesn't match."
		}
		return "the " + name + " library is missing or the wrong version."
	}

	for _, pkg := range ctx.Request.LockedPackages() {
		if pkg.Name() == name && pool.IsUnacceptableFixedOrLockedPackage(pkg) {
			facts.lock = true
			return "the locked " + pkg.PrettyVersion() + " is below your minimum-stability. Name it in the update command."
		}
	}

	found, _ := set.FindPackages(name, constraint, 0)
	if len(found) > 0 {
		list := PackageList(found, ctx.Verbose, pool, constraint, false)
		if rootConstraint, ok := set.RootRequire(name); ok && !anyMatches(found, rootConstraint) {
			if !facts.require.has(name) {
				facts.require.set(name, constraint.PrettyString())
			}
			return list + " doesn't fit " + ui.ManifestName() + "'s " + rootConstraint.PrettyString() + "."
		}
		for _, pkg := range ctx.Request.LockedPackages() {
			if pkg.Name() == name && !anyMatches(found, version.NewSingle(version.OpEQ, pkg.Version())) {
				facts.lock = true
				return "the lock file holds it at " + pkg.PrettyVersion() + ", and this update leaves it alone."
			}
		}
		if removals := pool.PolicyRemovedVersions(name, constraint); len(removals) > 0 {
			var descriptions []string
			for _, removal := range removals {
				descriptions = appendUnique(descriptions, removal.Reason.Description())
			}
			return "a dependency policy blocks " + list + ": " + strings.Join(descriptions, "; ") + "."
		}
		return list + " conflicts with another requirement."
	}

	found, _ = set.FindPackages(name, constraint, AllowUnacceptableStabilities)
	if len(found) > 0 {
		facts.stability = appendUnique(facts.stability, name)
		return "only " + PackageList(found, ctx.Verbose, pool, constraint, false) + " fits, and it's less stable than your minimum-stability."
	}

	found, _ = set.FindPackages(name, nil, AllowUnacceptableStabilities)
	if len(found) > 0 {
		facts.constraint = true
		return "no version fits. Pico found " + PackageList(found, ctx.Verbose, pool, constraint, false) + "."
	}
	facts.typo = true
	return "no repository has it."
}

// tries turns the facts into the steps the card suggests.
func (f *tryFacts) tries(withAll bool) []string {
	var tries []string
	for _, name := range f.require.keyList() {
		constraint, _ := f.require.get(name)
		argument := name + ":" + constraint
		if strings.ContainsAny(argument, " |<>*") {
			argument = `"` + argument + `"`
		}
		tries = append(tries, ui.Escape("pico require "+argument)+" <pico-muted>if that version suits you</pico-muted>")
	}
	if f.typo {
		tries = append(tries, "<pico-muted>Check the package name, or add the repository that has it.</pico-muted>")
	}
	if f.constraint {
		tries = append(tries, "<pico-muted>Change the constraint to fit a version that exists.</pico-muted>")
	}
	for _, name := range f.stability {
		tries = append(tries, "<pico-muted>Allow a less stable version, such as</pico-muted> "+ui.Escape(name+":@dev")+"<pico-muted>, or lower minimum-stability.</pico-muted>")
	}
	if withAll {
		tries = append(tries, "<pico-muted>Run the command again with</pico-muted> -W <pico-muted>to let locked packages change too.</pico-muted>")
	}
	if len(f.platform) > 0 {
		flags := make([]string, len(f.platform))
		onlyPHP := true
		for i, name := range f.platform {
			flags[i] = "--ignore-platform-req=" + name
			onlyPHP = onlyPHP && strings.HasPrefix(name, "php")
		}
		fix := "<pico-muted>Install what's missing, or add</pico-muted> "
		if onlyPHP {
			fix = "<pico-muted>Use a PHP that fits, or add</pico-muted> "
		}
		tries = append(tries, fix+ui.Escape(strings.Join(flags, " "))+" <pico-muted>to skip the check.</pico-muted>")
	}
	return tries
}
