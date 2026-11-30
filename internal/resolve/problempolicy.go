package resolve

import (
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/advisory"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/version"
)

// missingLockedPackageReason is getMissingLockedPackageReason: a locked package a filter list dropped.
func missingLockedPackageReason(pool *Pool, pkg packages.Interface) (string, string) {
	prefix := "- Package " + pkg.Name() + " " + pkg.PrettyVersion() + " (in the lock file) "
	reason := pool.PolicyRemovalReason(pkg.Name(), pkg.Version())
	if reason == nil {
		panic("Filter list removed locked package must have version removed from pool.")
	}
	return prefix, "was not loaded, because it " + policyRemovalSentence(reason, false)
}

// policyExcludedConflictAlternatives is formatPolicyExcludedConflictAlternatives: it names the versions a
// policy removed that the conflicts in the problem would not exclude.
func policyExcludedConflictAlternatives(rules []*Rule, ctx ProblemContext) string {
	rootConstraints := map[string]version.Constraint{}
	requireConstraints := map[string][]version.Constraint{}
	var conflictNames []string
	conflictConstraints := map[string][]version.Constraint{}
	for _, rule := range rules {
		switch rule.reason {
		case ReasonRootRequire:
			rootConstraints[rule.packageName] = rule.constraint
		case ReasonPackageRequires:
			requireConstraints[rule.link.Target] = append(requireConstraints[rule.link.Target], rule.link.Constraint)
		case ReasonPackageConflict:
			if _, ok := conflictConstraints[rule.link.Target]; !ok {
				conflictNames = append(conflictNames, rule.link.Target)
			}
			conflictConstraints[rule.link.Target] = append(conflictConstraints[rule.link.Target], rule.link.Constraint)
		}
	}
	var messages strings.Builder
	for _, name := range conflictNames {
		rootConstraint, hasRoot := rootConstraints[name]
		requires, hasRequires := requireConstraints[name]
		if !hasRoot && !hasRequires {
			continue
		}
		var removals []policyRemoval
		for _, removal := range ctx.Pool.PolicyRemovedVersions(name, rootConstraint) {
			// Removals recorded under a replaced name carry the replacer's version.
			if removal.Reason.PackageName != name {
				continue
			}
			matches := func(c version.Constraint) bool { return c.Matches(version.NewSingle(version.OpEQ, removal.Version)) }
			if slices.ContainsFunc(conflictConstraints[name], matches) || hasRequires && !slices.ContainsFunc(requires, matches) {
				continue
			}
			removals = append(removals, removal)
		}
		if len(removals) == 0 {
			continue
		}
		plural := len(removals) > 1
		versions := &versionMap{}
		var values []string
		for _, removal := range removals {
			versions.set(removal.Version, removal.Reason.PrettyVersion)
			values = append(values, removal.Reason.PrettyVersion)
		}
		if !ctx.Verbose {
			values = condenseVersionList(versions, values, 1, 16)
		}
		// Only the conflicts in the problem are checked; those of the removed versions are unknown.
		messages.WriteString("\n    - " + name + "[" + strings.Join(values, ", ") + "] " + pick(plural, "match", "matches") +
			" the requirements and " + pick(plural, "are", "is") + " not excluded by the conflicts above, but " +
			pick(plural, "were", "was") + " not loaded, " + policyRemovalReasons(removals, plural, ctx.RepositorySet))
	}
	return messages.String()
}

func pick(plural bool, many, one string) string {
	if plural {
		return many
	}
	return one
}

// policyRemovalSentence ends a sentence starting with "because they" or "because it", then the remedies.
func policyRemovalSentence(reason *PolicyRemovalReason, plural bool) string {
	remedy := reason.Remedy()
	if remedy != "" {
		remedy = " " + remedy
	}
	return reason.verb(plural) + " " + reason.Description() + "." + remedy + " To turn the feature off entirely, you can set " + reason.OffSwitch() + " to false."
}

// policyRemovalReasons is formatPolicyRemovalReasons: one sentence when a single policy removed the
// versions, otherwise the versions grouped by their reason.
func policyRemovalReasons(removals []policyRemoval, plural bool, set *RepositorySet) string {
	removals = loadCompleteAdvisories(removals, set)
	var types []string
	for _, removal := range removals {
		if !slices.Contains(types, removal.Reason.Type) {
			types = append(types, removal.Reason.Type)
		}
	}
	if len(types) == 1 {
		reasons := make([]*PolicyRemovalReason, len(removals))
		for i, removal := range removals {
			reasons[i] = removal.Reason
		}
		return "because " + pick(plural, "they ", "it ") + policyRemovalSentence(combineRemovals(reasons), plural)
	}
	var descriptions []string
	versionsByDescription := map[string][]string{}
	var remedies, offSwitches []string
	for _, removal := range removals {
		description := removal.Reason.Description()
		if _, ok := versionsByDescription[description]; !ok {
			descriptions = append(descriptions, description)
		}
		if !slices.Contains(versionsByDescription[description], removal.Reason.PrettyVersion) {
			versionsByDescription[description] = append(versionsByDescription[description], removal.Reason.PrettyVersion)
		}
		if remedy := removal.Reason.Remedy(); remedy != "" && !slices.Contains(remedies, remedy) {
			remedies = append(remedies, remedy)
		}
		if off := removal.Reason.OffSwitch(); !slices.Contains(offSwitches, off) {
			offSwitches = append(offSwitches, off)
		}
	}
	lines := make([]string, len(descriptions))
	for i, description := range descriptions {
		lines[i] = strings.Join(versionsByDescription[description], ", ") + ": " + description
	}
	remedies = append(remedies, "To turn a policy off entirely, you can set "+strings.Join(offSwitches, " or ")+" to false.")
	return "because:\n      - " + strings.Join(lines, "\n      - ") + "\n      " + strings.Join(remedies, " ")
}

// loadCompleteAdvisories swaps the pool's partial advisories for complete ones, which link to details.
func loadCompleteAdvisories(removals []policyRemoval, set *RepositorySet) []policyRemoval {
	var names []string
	versionsByName := map[string][]version.Constraint{}
	for _, removal := range removals {
		if removal.Reason.Type != RemovedAdvisories {
			continue
		}
		name := removal.Reason.PackageName
		if _, ok := versionsByName[name]; !ok {
			names = append(names, name)
		}
		versionsByName[name] = append(versionsByName[name], version.NewSingle(version.OpEQ, removal.Version))
	}
	var pkgs []packages.Interface
	for _, name := range names {
		found, _ := set.FindPackages(name, version.Create(versionsByName[name], false), 0)
		pkgs = append(pkgs, found...)
	}
	if len(pkgs) == 0 {
		return removals
	}
	repositories := make([]any, len(set.Repositories()))
	for i, repo := range set.Repositories() {
		repositories[i] = repo
	}
	matching, _, err := advisory.Matching(repositories, pkgs, false, true)
	if err != nil {
		return removals
	}
	complete := map[string]*advisory.Advisory{}
	for _, p := range matching {
		for _, a := range p.Advisories {
			complete[a.ID] = a
		}
	}
	if len(complete) == 0 {
		return removals
	}
	updated := slices.Clone(removals)
	for i, removal := range updated {
		if removal.Reason.Type != RemovedAdvisories {
			continue
		}
		reason := *removal.Reason
		reason.Advisories = make([]*advisory.Advisory, len(removal.Reason.Advisories))
		for j, a := range removal.Reason.Advisories {
			if found, ok := complete[a.ID]; ok {
				a = found
			}
			reason.Advisories[j] = a
		}
		updated[i].Reason = &reason
	}
	return updated
}
