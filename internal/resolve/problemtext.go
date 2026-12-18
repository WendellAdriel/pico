package resolve

import (
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpsort"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/version"
)

// Environment is what problem descriptions ask the PHP runtime Composer runs on.
type Environment struct {
	// ExtensionLoaded is extension_loaded; nil reports every extension as missing.
	ExtensionLoaded func(name string) bool
	// IniPaths is IniHelper::getAll: the loaded php.ini, or "", then the scanned ini files.
	IniPaths []string
	// InTestSuite drops the hint Composer leaves out while PHPUnit runs, which its fixtures expect.
	InTestSuite bool
	// SetHint names a Pico PHP build that has the missing extensions, as a Try line for the card only;
	// nil or "" adds nothing.
	SetHint func(extensions []string) string
}

func (e Environment) extensionLoaded(name string) bool {
	return e.ExtensionLoaded != nil && e.ExtensionLoaded(name)
}

// ProblemContext is what describing a problem needs, as the arguments of Problem::getPrettyString.
type ProblemContext struct {
	RepositorySet *RepositorySet
	Request       *Request
	Pool          *Pool
	Verbose       bool
	// Installed holds the pool IDs of the present packages, as getPresentMap(true).
	Installed   map[int]bool
	Environment Environment
}

// PrettyString is SolverProblemsException::getPrettyString: every problem, then hints.
// composerPackageVersionsHint is part of Composer's problem text, which only plain output prints.
const composerPackageVersionsHint = "<warning>ocramius/package-versions only provides support for Composer 2 in 1.8+, which requires PHP 7.4.</warning>\nIf you can not upgrade PHP you can require <info>composer/package-versions-deprecated</info> to resolve this with PHP 7.0+."

func (e *SolverProblemsError) PrettyString(ctx ProblemContext, isDevExtraction bool) string {
	text, _, _ := e.Report(ctx, isDevExtraction)
	return text
}

// Report is PrettyString, plus each problem in Pico's sentences and the steps that may fix them.
func (e *SolverProblemsError) Report(ctx ProblemContext, isDevExtraction bool) (text string, problems [][]string, tries []string) {
	ctx.Installed = map[int]bool{}
	for _, pkg := range ctx.Request.PresentMap() {
		ctx.Installed[pkg.ID()] = true
	}
	var texts []string
	var missingExtensions []string
	causedByLock := false
	facts := &tryFacts{}
	for _, problem := range e.Problems {
		text := problem.PrettyString(ctx) + "\n"
		if !slices.Contains(texts, text) {
			texts = append(texts, text)
			problems = append(problems, problem.explain(ctx, facts))
		}
		for _, section := range problem.sections {
			for _, rule := range section {
				if required := rule.requiredPackage(); strings.HasPrefix(required, "ext-") && !slices.Contains(missingExtensions, required) {
					missingExtensions = append(missingExtensions, required)
				}
			}
		}
		causedByLock = causedByLock || problem.isCausedByLock(ctx)
	}
	text = "\n"
	for i, problem := range texts {
		text += "  Problem " + strconv.Itoa(i+1) + problem
	}
	var hints []string

	if !isDevExtraction && (strings.Contains(text, "could not be found") || strings.Contains(text, "no matching package found")) {
		hints = append(hints, "Potential causes:\n - A typo in the package name\n - The package is not available in a stable-enough version according to your minimum-stability setting\n   see <https://getcomposer.org/doc/04-schema.md#minimum-stability-root-only> for more details.\n - It's a private package and you forgot to add a custom repository to find it\n\nRead <https://getcomposer.org/doc/articles/troubleshooting.md> for further common problems.")
	}
	if len(missingExtensions) > 0 {
		hints = append(hints, extensionHint(ctx.Environment.IniPaths, missingExtensions))
	}
	withAll := causedByLock && !isDevExtraction && !ctx.Request.UpdateAllowTransitiveRootDependencies()
	if withAll {
		hints = append(hints, "Use the option --with-all-dependencies (-W) to allow upgrades, downgrades and removals for packages currently locked to specific versions.")
	}
	pluginAPIMismatch := strings.Contains(text, "found composer-plugin-api[2.0.0] but it does not match")
	if pluginAPIMismatch && strings.Contains(text, "- ocramius/package-versions") {
		hints = append(hints, composerPackageVersionsHint)
	}
	if pluginAPIMismatch && !ctx.Environment.InTestSuite {
		hints = append(hints, "You are using Composer 2, which some of your plugins seem to be incompatible with. Make sure you update your plugins or report a plugin-issue to ask them to support Composer 2.")
	}
	if len(hints) > 0 {
		text += "\n" + strings.Join(hints, "\n\n")
	}
	tries = facts.tries(withAll || facts.lock)
	if len(missingExtensions) > 0 && ctx.Environment.SetHint != nil {
		if hint := ctx.Environment.SetHint(missingExtensions); hint != "" {
			tries = append(tries, hint)
		}
	}
	return text, problems, tries
}

func extensionHint(paths, missingExtensions []string) string {
	if len(paths) == 0 || paths[0] == "" {
		if len(paths) <= 1 {
			return ""
		}
		paths = paths[1:]
	}
	arguments := make([]string, len(missingExtensions))
	for i, extension := range missingExtensions {
		arguments[i] = "--ignore-platform-req=" + extension
	}
	return "To enable extensions, verify that they are enabled in your .ini files:\n    - " + strings.Join(paths, "\n    - ") +
		"\nYou can also run `php --ini` in a terminal to see which files are used by PHP in CLI mode." +
		"\nAlternatively, you can run Composer with `" + strings.Join(arguments, " ") + "` to temporarily ignore these required extensions."
}

// PrettyString is Problem::getPrettyString.
func (p *Problem) PrettyString(ctx ProblemContext) string {
	reasons := p.Rules()
	if len(reasons) == 1 && reasons[0].reason == ReasonRootRequire {
		rule := reasons[0]
		if len(ctx.Pool.WhatProvides(rule.packageName, rule.constraint)) == 0 {
			prefix, reason := missingPackageReason(ctx, rule.packageName, rule.constraint)
			return "\n    " + prefix + reason
		}
	}
	if len(reasons) == 1 && reasons[0].reason == ReasonLockedFilterListRemoved {
		prefix, reason := missingLockedPackageReason(ctx.Pool, reasons[0].pkg)
		return "\n    " + prefix + reason
	}
	phpsort.Usort(reasons, func(a, b *Rule) int {
		if priorityA, priorityB := rulePriority(a), rulePriority(b); priorityA != priorityB {
			return priorityB - priorityA
		}
		return phpsort.CompareStrings(sortableString(ctx.Pool, a), sortableString(ctx.Pool, b))
	})
	return formatDeduplicatedRules(reasons, "    ", ctx) + policyExcludedConflictAlternatives(reasons, ctx)
}

func rulePriority(rule *Rule) int {
	switch rule.reason {
	case ReasonFixed, ReasonLockedFilterListRemoved:
		return 3
	case ReasonRootRequire:
		return 2
	case ReasonPackageConflict, ReasonPackageRequires:
		return 1
	}
	return 0
}

func sortableString(pool *Pool, rule *Rule) string {
	switch rule.reason {
	case ReasonRootRequire:
		return rule.packageName
	case ReasonFixed, ReasonLockedFilterListRemoved, ReasonPackageAlias, ReasonPackageInverseAlias:
		return describePackage(rule.pkg)
	case ReasonPackageConflict, ReasonPackageRequires:
		source := rule.sourcePackage(pool)
		return describePackage(source) + "//" + linkPrettyString(rule.link, source)
	case ReasonPackageSameName:
		return rule.packageName
	}
	parts := make([]string, len(rule.literals))
	for i, literal := range rule.literals {
		parts[i] = strconv.Itoa(literal)
	}
	return strings.Join(parts, "-")
}

func (p *Problem) isCausedByLock(ctx ProblemContext) bool {
	for _, section := range p.sections {
		for _, rule := range section {
			if rule.isCausedByLock(ctx) {
				return true
			}
		}
	}
	return false
}

// pcreNonSpace is PCRE's \S, which unlike RE2's also excludes the vertical tab.
const pcreNonSpace = `[^ \t\n\v\f\r]`

var (
	dedupMessage   = lazyregexp.New(`^(` + pcreNonSpace + `+) (` + pcreNonSpace + `+) (requires|conflicts)`)
	dedupPrefix    = lazyregexp.New(`^` + pcreNonSpace + `+ ` + pcreNonSpace + `+ `)
	pluralRelation = lazyregexp.New(`^(%s%s (?:require|conflict))s`)
)

func formatDeduplicatedRules(rules []*Rule, indent string, ctx ProblemContext) string {
	var messages []string
	templates := map[string]*orderedMap[*versionMap]{}
	for _, rule := range rules {
		message := rule.PrettyString(ctx)
		if match := dedupMessage.FindStringSubmatch(message); match != nil && (rule.reason == ReasonPackageRequires || rule.reason == ReasonPackageConflict) {
			template := dedupPrefix.ReplaceAllLiteralString(strings.ReplaceAll(message, "%", "%%"), "%s%s ")
			messages = append(messages, template)
			if templates[template] == nil {
				templates[template] = &orderedMap[*versionMap]{}
			}
			versions := getOrCreate(templates[template], match[1])
			normalized, err := version.Normalize(match[2])
			if err != nil {
				normalized = match[2]
			}
			versions.set(normalized, match[2])
			removed := ctx.Pool.RemovedVersionsByPackage(rule.sourcePackage(ctx.Pool))
			for _, v := range removed.keyList() {
				pretty, _ := removed.get(v)
				versions.set(v, pretty)
			}
		} else if message != "" {
			messages = append(messages, message)
		}
	}

	var result []string
	var done []string
	for _, message := range messages {
		if slices.Contains(done, message) {
			continue
		}
		done = append(done, message)
		byPackage, isTemplate := templates[message]
		if !isTemplate {
			result = append(result, message)
			continue
		}
		// Like Composer, the singular "require" or "conflict" sticks for the template's later packages.
		template := message
		for _, name := range byPackage.keyList() {
			versionsMap, _ := byPackage.get(name)
			versions := sortedVersionValues(versionsMap)
			if !ctx.Verbose {
				versions = condenseVersionList(versionsMap, versions, 1, 16)
			}
			versionText := " " + firstOr(versions)
			if len(versions) > 1 {
				template = pluralRelation.ReplaceAllString(template, "$1")
				versionText = "[" + strings.Join(versions, ", ") + "]"
			}
			result = append(result, name+versionText+strings.ReplaceAll(strings.TrimPrefix(template, "%s%s"), "%%", "%"))
		}
	}
	return "\n" + indent + "- " + strings.Join(result, "\n"+indent+"- ")
}

func firstOr(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

// sortedVersions orders a version map's keys with version_compare, as uksort does.
func sortedVersions(versions *versionMap) []string {
	keys := versions.keyList()
	phpsort.Usort(keys, version.CompareVersions)
	return keys
}

func sortedVersionValues(versions *versionMap) []string {
	keys := sortedVersions(versions)
	values := make([]string, len(keys))
	for i, key := range keys {
		values[i], _ = versions.get(key)
	}
	return values
}

var majorVersion = lazyregexp.New(`^(\d+)\..*`)

// condenseVersionList shortens a long list to the first and last version of each major version.
// keys and values are the version map's sorted keys and pretty versions.
func condenseVersionList(versions *versionMap, values []string, maxVersions, maxDev int) []string {
	if len(values) <= maxVersions {
		return values
	}
	keys := sortedVersions(versions)
	var groups orderedMap[[]string]
	for i, key := range keys {
		group := majorVersion.ReplaceAllString(key, "$1")
		if len(key) >= 4 && strings.EqualFold(key[:4], "dev-") {
			group = "dev"
		}
		list, _ := groups.get(group)
		groups.set(group, append(list, values[i]))
	}
	var filtered []string
	for _, group := range groups.keyList() {
		list, _ := groups.get(group)
		limit := maxVersions
		if group == "dev" {
			limit = maxDev
		}
		if len(list) > limit {
			filtered = append(filtered, list[0], "...", list[len(list)-1])
		} else {
			filtered = append(filtered, list...)
		}
	}
	return filtered
}

// PackageList is Problem::getPackageList: each name with its versions, like "a/a[1.0, 2.0]".
func PackageList(pkgs []packages.Interface, verbose bool, pool *Pool, constraint version.Constraint, useRemovedVersionGroup bool) string {
	type prepared struct {
		name     string
		versions *versionMap
	}
	var byName orderedMap[*prepared]
	defaultBranch := map[string]bool{}
	for _, pkg := range pkgs {
		entry, ok := byName.get(pkg.Name())
		if !ok {
			entry = &prepared{versions: &versionMap{}}
			byName.set(pkg.Name(), entry)
		}
		entry.name = pkg.PrettyName()
		pretty := pkg.PrettyVersion()
		if alias, isAlias := pkg.(*packages.Alias); isAlias {
			pretty += " (alias of " + alias.AliasOf().PrettyVersion() + ")"
		}
		entry.versions.set(pkg.Version(), pretty)
		if pool != nil && constraint != nil {
			removed := pool.RemovedVersions(pkg.Name(), constraint)
			for _, v := range removed.keyList() {
				value, _ := removed.get(v)
				entry.versions.set(v, value)
			}
		}
		if pool != nil && useRemovedVersionGroup {
			removed := pool.RemovedVersionsByPackage(pkg)
			for _, v := range removed.keyList() {
				value, _ := removed.get(v)
				entry.versions.set(v, value)
			}
		}
		if isDefaultBranch(pkg) {
			defaultBranch[pkg.Name()] = true
		}
	}
	var parts []string
	for _, name := range byName.keyList() {
		entry, _ := byName.get(name)
		if defaultBranch[name] {
			entry.versions.delete(version.DefaultBranchAlias)
		}
		values := sortedVersionValues(entry.versions)
		if !verbose {
			values = condenseVersionList(entry.versions, values, 4, 16)
		}
		parts = append(parts, entry.name+"["+strings.Join(values, ", ")+"]")
	}
	return strings.Join(parts, ", ")
}

// isDefaultBranch is isDefaultBranch: an alias is never the default branch itself.
func isDefaultBranch(pkg packages.Interface) bool {
	if _, ok := pkg.(*packages.Alias); ok {
		return false
	}
	return pkg.Data().IsDefaultBranch
}

func hasMultipleNames(pkgs []packages.Interface) bool {
	for _, pkg := range pkgs {
		if pkg.Name() != pkgs[0].Name() {
			return true
		}
	}
	return false
}

func constraintToText(constraint version.Constraint) string {
	if constraint == nil {
		return ""
	}
	single, ok := constraint.(*version.Single)
	if !ok || single.Op() != version.OpEQ || strings.HasPrefix(single.Version(), "dev-") {
		return " " + constraint.PrettyString()
	}
	pretty := constraint.PrettyString()
	if !exactVersion.MatchString(pretty) {
		return " " + pretty + " (exact version match)"
	}
	versions := []string{pretty}
	for i := 3 - strings.Count(pretty, "."); i > 0; i-- {
		versions = append(versions, versions[len(versions)-1]+".0")
	}
	if len(versions) == 1 {
		return " " + pretty + " (exact version match: " + pretty + ")"
	}
	return " " + pretty + " (exact version match: " + strings.Join(versions[:len(versions)-1], ", ") + " or " + versions[len(versions)-1] + ")"
}

var (
	exactVersion      = lazyregexp.New(`^\d+(?:\.\d+)*\n?$`)
	devHashConstraint = lazyregexp.New(`^dev-.*#.*`)
	inlineAliasSuffix = lazyregexp.New(` +as +([^,\s|]+)\n?$`)
	validPackageChars = lazyregexp.New(`^[A-Za-z0-9_./-]+\n?$`)
	packageNameChars  = lazyregexp.New(`[A-Za-z0-9_./-]+`)
)

func requiresPrefix(name string, constraint version.Constraint, suffix string) string {
	return "- Root composer.json requires " + name + constraintToText(constraint) + suffix
}

func providersList(set *RepositorySet, name string, maxProviders int) (string, bool) {
	providers, err := set.Providers(name)
	if err != nil || len(providers) == 0 {
		return "", false
	}
	shown := providers
	if len(providers) > maxProviders+1 {
		shown = providers[:maxProviders]
	}
	var b strings.Builder
	for _, provider := range shown {
		description := ""
		if provider.Description != nil && *provider.Description != "" {
			text := *provider.Description
			if len(text) > 100 {
				text = text[:100]
			}
			description = " " + text
		}
		b.WriteString("      - " + provider.Name + description + "\n")
	}
	if len(providers) > maxProviders+1 {
		b.WriteString("      ... and " + strconv.Itoa(len(providers)-maxProviders) + " more.\n")
	}
	return b.String(), true
}

// missingPackageReason is Problem::getMissingPackageReason: why nothing satisfies a requirement.
func missingPackageReason(ctx ProblemContext, name string, constraint version.Constraint) (string, string) {
	pool, set := ctx.Pool, ctx.RepositorySet
	if packages.IsPlatformPackage(name) {
		lower := strings.ToLower(name)
		switch {
		case strings.HasPrefix(lower, "php") || name == "hhvm":
			msg := requiresPrefix(name, constraint, " but ")
			if name == "hhvm" && len(pool.WhatProvides(name, nil)) > 0 {
				return msg, "your HHVM version does not satisfy that requirement."
			}
			if name == "hhvm" {
				return msg, "HHVM was not detected on this machine, make sure it is in your PATH."
			}
			v, ok := platformPackageVersion(pool, name)
			if !ok {
				return msg, `the ` + name + ` package is disabled by your platform config. Enable it again with "composer config platform.` + name + ` --unset".`
			}
			return msg, "your " + name + " version (" + v + ") does not satisfy that requirement."
		case strings.HasPrefix(lower, "ext-"):
			if strings.Contains(name, " ") {
				return "- ", "PHP extension " + name + " should be required as " + strings.ReplaceAll(name, " ", "-") + "."
			}
			ext := name[4:]
			msg := "- Root composer.json requires PHP extension " + name + constraintToText(constraint) + " but "
			v, ok := platformPackageVersion(pool, name)
			if ok {
				return msg, "it has the wrong version installed (" + v + ")."
			}
			providers, hasProviders := providersList(set, name, 5)
			if hasProviders {
				providers = "\n\n      Alternatively you can require one of these packages that provide the extension (or parts of it):\n" +
					"      <warning>Keep in mind that the suggestions are automated and may not be valid or safe to use</warning>\n" + providers
			}
			if ctx.Environment.extensionLoaded(ext) {
				return msg, `the ` + name + ` package is disabled by your platform config. Enable it again with "composer config platform.` + name + ` --unset".` + providers
			}
			return msg, "it is missing from your system. Install or enable PHP's " + ext + " extension." + providers
		case strings.HasPrefix(lower, "lib-"):
			msg := "- Root composer.json requires linked library " + name + constraintToText(constraint) + " but "
			if lower == "lib-icu" {
				if ctx.Environment.extensionLoaded("intl") {
					return msg, "it has the wrong version installed, try upgrading the intl extension."
				}
				return msg, "it is missing from your system, make sure the intl extension is loaded."
			}
			providers, hasProviders := providersList(set, name, 5)
			if hasProviders {
				providers = "\n\n      Alternatively you can require one of these packages that provide the library (or parts of it):\n" +
					"      <warning>Keep in mind that the suggestions are automated and may not be valid or safe to use</warning>\n" + providers
			}
			return msg, "it has the wrong version installed or is missing from your system, make sure to load the extension providing it." + providers
		}
	}

	var lockedPackage packages.Interface
	for _, pkg := range ctx.Request.LockedPackages() {
		if pkg.Name() == name {
			lockedPackage = pkg
			if pool.IsUnacceptableFixedOrLockedPackage(pkg) {
				return "- ", pkg.PrettyName() + " is fixed to " + pkg.PrettyVersion() + " (lock file version) by a partial update but that version is rejected by your minimum-stability. Make sure you list it as an argument for the update command."
			}
			break
		}
	}

	if single, ok := constraint.(*version.Single); ok && single.Op() == version.OpEQ && devHashConstraint.MatchString(constraint.PrettyString()) {
		withoutAlias := inlineAliasSuffix.ReplaceAllString(constraint.PrettyString(), "")
		found, _ := set.FindPackages(name, version.NewMulti([]version.Constraint{
			version.NewSingle(version.OpEQ, withoutAlias),
			version.NewSingle(version.OpEQ, strings.ReplaceAll(withoutAlias, "#", "+")),
		}, false), 0)
		if len(found) > 0 {
			return requiresPrefix(name, constraint, ", "), "found " + PackageList(found, ctx.Verbose, pool, constraint, false) + `. The # character in branch names is replaced by a + character. Make sure to require it as "` + strings.ReplaceAll(constraint.PrettyString(), "#", "+") + `".`
		}
	}

	found, _ := set.FindPackages(name, constraint, 0)
	if len(found) > 0 {
		list := PackageList(found, ctx.Verbose, pool, constraint, false)
		conflictWord := pluralWord(found, "these conflict", "it conflicts")
		if rootConstraint, ok := set.RootRequire(name); ok && !anyMatches(found, rootConstraint) {
			return requiresPrefix(name, constraint, ", "), "found " + list + " but " + conflictWord + " with your root composer.json require (" + rootConstraint.PrettyString() + ")."
		}
		for _, providedName := range found[0].Names(true) {
			if temporary, ok := set.TemporaryConstraint(providedName); ok && !anyMatches(found, temporary) {
				return requiresPrefix(providedName, constraint, ", "), "found " + list + " but " + conflictWord + " with your temporary update constraint (" + providedName + ":" + temporary.PrettyString() + ")."
			}
		}
		if lockedPackage != nil && !anyMatches(found, version.NewSingle(version.OpEQ, lockedPackage.Version())) {
			return requiresPrefix(name, constraint, ", "), "found " + list + " but the package is fixed to " + lockedPackage.PrettyVersion() + " (lock file version) by a partial update and that version does not match. Make sure you list it as an argument for the update command."
		}
		if removals := pool.PolicyRemovedVersions(name, constraint); len(removals) > 0 {
			return requiresPrefix(name, constraint, ", "), "found " + list + " but these were not loaded, " + policyRemovalReasons(removals, true, set)
		}
		if !slices.ContainsFunc(found, func(p packages.Interface) bool { return !isLockRepository(p) }) {
			return requiresPrefix(name, constraint, ", "), "found " + list + " in the lock file but not in remote repositories, make sure you avoid updating this package to keep the one from the lock file."
		}
		return requiresPrefix(name, constraint, ", "), "found " + list + " but these were not loaded, likely because " + pluralWord(found, "they conflict", "it conflicts") + " with another require."
	}

	found, _ = set.FindPackages(name, constraint, AllowUnacceptableStabilities)
	if len(found) > 0 {
		if all, _ := set.FindPackages(name, constraint, AllowShadowedRepositories); len(all) > 0 {
			return checkForLowerPriorityRepository(ctx, name, found, all, "minimum-stability", constraint)
		}
		return requiresPrefix(name, constraint, ", "), "found " + PackageList(found, ctx.Verbose, pool, constraint, false) + " but " + pluralWord(found, "these do", "it does") + " not match your minimum-stability."
	}

	found, _ = set.FindPackages(name, nil, AllowUnacceptableStabilities)
	if len(found) > 0 {
		if all, _ := set.FindPackages(name, constraint, AllowShadowedRepositories); len(all) > 0 {
			return checkForLowerPriorityRepository(ctx, name, found, all, "constraint", constraint)
		}
		suffix := ""
		if single, ok := constraint.(*version.Single); ok && single.Version() == "dev-master" {
			for _, candidate := range found {
				if candidate.Version() == "dev-default" || candidate.Version() == "dev-main" {
					suffix = " Perhaps dev-master was renamed to " + candidate.PrettyVersion() + "?"
					break
				}
			}
		}
		if found[0].Data().Kind == packages.KindRoot {
			suffix = " See https://getcomposer.org/dep-on-root for details and assistance."
		}
		return requiresPrefix(name, constraint, ", "), "found " + PackageList(found, ctx.Verbose, pool, constraint, false) + " but " + pluralWord(found, "these do", "it does") + " not match the constraint." + suffix
	}

	if !validPackageChars.MatchString(name) {
		return "- Root composer.json requires " + name + ", it ", `could not be found, it looks like its name is invalid, "` + packageNameChars.ReplaceAllString(name, "") + `" is not allowed in package names.`
	}
	if providers, ok := providersList(set, name, 15); ok {
		return requiresPrefix(name, constraint, ", it "), "could not be found in any version, but the following packages provide it:\n" + providers + "      Consider requiring one of these to satisfy the " + name + " requirement."
	}
	return "- Root composer.json requires " + name + ", it ", "could not be found in any version, there may be a typo in the package name."
}

func pluralWord(pkgs []packages.Interface, plural, singular string) string {
	if hasMultipleNames(pkgs) {
		return plural
	}
	return singular
}

func anyMatches(pkgs []packages.Interface, constraint version.Constraint) bool {
	return slices.ContainsFunc(pkgs, func(p packages.Interface) bool {
		return constraint.Matches(version.NewSingle(version.OpEQ, p.Version()))
	})
}

func isLockRepository(pkg packages.Interface) bool {
	_, ok := pkg.Repository().(*repository.Lock)
	return ok
}

func repositoryName(pkg packages.Interface) string {
	if repo := pkg.Repository(); repo != nil {
		return repo.Name()
	}
	return ""
}

func checkForLowerPriorityRepository(ctx ProblemContext, name string, higher, all []packages.Interface, reason string, constraint version.Constraint) (string, string) {
	var next []packages.Interface
	for _, pkg := range all {
		if len(next) > 0 && pkg.Repository() != next[0].Repository() {
			break
		}
		next = append(next, pkg)
	}
	nextList := PackageList(next, ctx.Verbose, ctx.Pool, constraint, false)
	if top := higher[0]; top.Data().Kind == packages.KindRoot {
		return requiresPrefix(name, constraint, ", it is "), "satisfiable by " + nextList + " from " + repositoryName(next[0]) + " but " + top.PrettyName() + " " + top.PrettyVersion() + " is the root package and cannot be modified. See https://getcomposer.org/dep-on-root for details and assistance."
	}
	higherList := PackageList(higher, ctx.Verbose, ctx.Pool, constraint, false)
	if isLockRepository(next[0]) {
		singular := len(higher) == 1
		suggestion := "Make sure you either fix the " + reason + " or avoid updating this package to keep the one present in the lock file (" + nextList + ")."
		if data := next[0].Data(); phpjson.Deref(data.DistType) == "path" && symlinked(data) {
			suggestion = "Make sure you fix the " + reason + " as packages installed from symlinked path repos are updated even in partial updates and the one from the lock file can thus not be used."
		}
		doWord, isWord := "these do", "are"
		if singular {
			doWord, isWord = "it does", "is"
		}
		return requiresPrefix(name, constraint, ", "), "found " + higherList + " but " + doWord + " not match your " + reason + " and " + isWord + " therefore not installable. " + suggestion
	}
	return requiresPrefix(name, constraint, ", it is "), "satisfiable by " + nextList + " from " + repositoryName(next[0]) + " but " + higherList + " from " + repositoryName(higher[0]) + " has higher repository priority. The packages from the higher priority repository do not match your " + reason + " and are therefore not installable. That repository is canonical so the lower priority repo's packages are not installable. See https://getcomposer.org/repoprio for details and assistance."
}

// platformPackageVersion is getPlatformPackageVersion: the version the pool offers for a platform
// package, preferring the platform repository's, or false when the pool has none.
func platformPackageVersion(pool *Pool, name string) (string, bool) {
	available := pool.WhatProvides(name, nil)
	if len(available) == 0 {
		return "", false
	}
	selected := available[0]
	for _, pkg := range available {
		if _, ok := pkg.Repository().(*repository.Platform); ok {
			selected = pkg
			break
		}
	}
	if selected.Name() != name {
		for _, link := range concatLinks(selected.Links(packages.Provide), selected.Links(packages.Replace)) {
			if link.Target == name {
				return link.PrettyConstraint + " " + link.Description[:len(link.Description)-1] + "d by " + packages.PrettyString(selected), true
			}
		}
	}
	v := selected.PrettyVersion()
	data := selected.Data()
	if data.Kind != packages.KindPackage && data.Extra != nil {
		if value, ok := data.Extra.GetString("config.platform"); ok && value == true {
			v += "; " + strings.ReplaceAll(phpjson.Deref(data.Description), "Package ", "")
		}
	}
	return v, true
}

func concatLinks(a, b packages.Links) packages.Links {
	return append(append(packages.Links{}, a...), b...)
}
