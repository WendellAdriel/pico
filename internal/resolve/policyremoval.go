package resolve

import (
	"slices"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/advisory"
	"github.com/WendellAdriel/pico/internal/filterlist"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/policy"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// The policies that remove versions from the pool.
const (
	RemovedAbandoned  = "abandoned"
	RemovedAdvisories = "advisories"
	RemovedFilterList = "filter-list"
	RemovedCooldown   = "cooldown"
)

// CooldownRemedy tells how to get past the cooldown policy.
const CooldownRemedy = `To exempt the package from the cooldown policy, add it to the "policy.cooldown.ignore" config, or run the command with --no-cooldown for a one-off bypass.`

// PolicyRemovalReason is why a policy removed a package version from the pool.
type PolicyRemovalReason struct {
	Type          string
	PackageName   string
	PrettyVersion string
	Advisories    []*advisory.Advisory
	FilterEntries []*filterlist.Entry
	Cooldown      *CooldownRemoval
}

// CooldownRemoval tells when a version withheld by the cooldown policy was published and becomes available.
type CooldownRemoval struct {
	ReleaseDate time.Time
	AvailableIn string
	// Source is "published-time", or "time" when only the package-supplied date was known.
	Source string
}

// combineRemovals is PolicyRemovalReason::combine over reasons of one policy.
func combineRemovals(reasons []*PolicyRemovalReason) *PolicyRemovalReason {
	first := reasons[0]
	combined := &PolicyRemovalReason{Type: first.Type, PackageName: first.PackageName, PrettyVersion: first.PrettyVersion}
	seenAdvisories := map[string]bool{}
	seenEntries := map[*filterlist.Entry]bool{}
	for _, reason := range reasons {
		for _, a := range reason.Advisories {
			if !seenAdvisories[a.ID] {
				seenAdvisories[a.ID] = true
				combined.Advisories = append(combined.Advisories, a)
			}
		}
		for _, entry := range reason.FilterEntries {
			if !seenEntries[entry] {
				seenEntries[entry] = true
				combined.FilterEntries = append(combined.FilterEntries, entry)
			}
		}
		// Point at the version that becomes available soonest.
		if reason.Cooldown != nil && (combined.Cooldown == nil || reason.Cooldown.ReleaseDate.Before(combined.Cooldown.ReleaseDate)) {
			combined.Cooldown = reason.Cooldown
			combined.PrettyVersion = reason.PrettyVersion
		}
	}
	return combined
}

func (r *PolicyRemovalReason) verb(plural bool) string {
	switch {
	case r.Type == RemovedFilterList && plural:
		return "were"
	case r.Type == RemovedFilterList:
		return "was"
	case plural:
		return "are"
	}
	return "is"
}

// Description ends the sentence "because it is ...".
func (r *PolicyRemovalReason) Description() string {
	switch r.Type {
	case RemovedAbandoned:
		return "abandoned"
	case RemovedAdvisories:
		return `affected by security advisories ("` + strings.Join(r.linkedAdvisoryIDs(), `", "`) + `")`
	case RemovedFilterList:
		var descriptions []string
		for _, list := range r.filterListDescriptions() {
			descriptions = append(descriptions, list[1])
		}
		return strings.Join(descriptions, ", ")
	}
	availableIn := ""
	if r.Cooldown != nil {
		source := ""
		if r.Cooldown.Source == "time" {
			source = ", based on the package-supplied time field as the repository provides no published-time"
		}
		availableIn = " (available in " + r.Cooldown.AvailableIn + source + ")"
	}
	return `still in the cooldown period configured in "policy.cooldown"` + availableIn
}

// Remedy tells how to ignore the policy for the package.
func (r *PolicyRemovalReason) Remedy() string {
	switch r.Type {
	case RemovedAbandoned:
		return ""
	case RemovedAdvisories:
		return r.advisoryDetailsHint() + ` To ignore the advisories, add their IDs to the "policy.advisories.ignore-id" config or add the package to "policy.advisories.ignore".`
	case RemovedFilterList:
		return "To ignore filters for this package, add the package to the " + r.quotedLists("ignore") + " config."
	}
	return CooldownRemedy
}

// OffSwitch names the settings that turn the policy off.
func (r *PolicyRemovalReason) OffSwitch() string {
	if r.Type == RemovedFilterList {
		return r.quotedLists("block")
	}
	return `"policy.` + r.Type + `.block"`
}

func (r *PolicyRemovalReason) quotedLists(setting string) string {
	var names []string
	for _, list := range r.filterListDescriptions() {
		names = append(names, `"policy.`+list[0]+"."+setting+`"`)
	}
	return strings.Join(names, " and ")
}

func (r *PolicyRemovalReason) linkedAdvisoryIDs() []string {
	ids := make([]string, 0, len(r.Advisories))
	for _, a := range r.Advisories {
		switch {
		case a.Complete && a.Link != nil && *a.Link != "":
			ids = append(ids, "<href="+ui.Escape(*a.Link)+">"+a.ID+"</>")
		case strings.HasPrefix(a.ID, "PKSA-"):
			ids = append(ids, "<href="+ui.Escape("https://packagist.org/security-advisories/"+a.ID)+">"+a.ID+"</>")
		default:
			ids = append(ids, a.ID)
		}
	}
	return ids
}

func (r *PolicyRemovalReason) advisoryDetailsHint() string {
	for _, a := range r.Advisories {
		if !strings.HasPrefix(a.ID, "PKSA-") {
			return "Review the advisory details above for more information."
		}
	}
	return "Go to https://packagist.org/security-advisories/ to find advisory details."
}

// filterListDescriptions pairs each list name with its description, in entry order.
func (r *PolicyRemovalReason) filterListDescriptions() [][2]string {
	var names []string
	parts := map[string][]string{}
	for _, entry := range r.FilterEntries {
		part := ""
		if entry.Source != nil && truthyString(*entry.Source) {
			part += " reported by " + *entry.Source
		}
		if entry.URL != nil && truthyString(*entry.URL) {
			part += " (see " + *entry.URL + ")"
		}
		if entry.Reason != nil && truthyString(*entry.Reason) {
			part += " reason: " + *entry.Reason
		}
		if _, ok := parts[entry.List]; !ok {
			names = append(names, entry.List)
		}
		parts[entry.List] = append(parts[entry.List], part)
	}
	result := make([][2]string, 0, len(names))
	for _, name := range names {
		action := "filtered by "
		if name == policy.Malware {
			action = "flagged as "
		}
		result = append(result, [2]string{name, action + name + strings.Join(parts[name], ", ")})
	}
	return result
}

// truthyString is PHP's (bool) cast of a string.
func truthyString(s string) bool { return s != "" && s != "0" }

// policyRemovals maps package names to the versions policies removed, with the reason, in insertion order.
type policyRemovals struct {
	names    []string
	versions map[string]*orderedMap[*PolicyRemovalReason]
}

func (p *policyRemovals) clone() *policyRemovals {
	out := &policyRemovals{versions: map[string]*orderedMap[*PolicyRemovalReason]{}}
	if p == nil {
		return out
	}
	out.names = slices.Clone(p.names)
	for name, versions := range p.versions {
		copied := &orderedMap[*PolicyRemovalReason]{}
		for _, v := range versions.keyList() {
			reason, _ := versions.get(v)
			copied.set(v, reason)
		}
		out.versions[name] = copied
	}
	return out
}

func (p *policyRemovals) get(name, normalizedVersion string) *PolicyRemovalReason {
	if p == nil || p.versions[name] == nil {
		return nil
	}
	reason, _ := p.versions[name].get(normalizedVersion)
	return reason
}

// record is Pool::recordPolicyRemoval: the removal is kept under every name of the package, but a
// replacer never hides the removal of the package itself.
func (p *policyRemovals) record(pkg packages.Interface, reason *PolicyRemovalReason) {
	for _, name := range pkg.Names(false) {
		existing := p.get(name, pkg.Version())
		if existing != nil && (existing.PackageName == name || pkg.Name() != name) {
			continue
		}
		if p.versions[name] == nil {
			p.names = append(p.names, name)
			p.versions[name] = &orderedMap[*PolicyRemovalReason]{}
		}
		p.versions[name].set(pkg.Version(), reason)
	}
}

// policyRemoval is one removed version.
type policyRemoval struct {
	Version string
	Reason  *PolicyRemovalReason
}

// PolicyRemovedVersions returns the versions of name policies removed that the constraint accepts, in
// ascending version order. A nil constraint accepts all.
func (p *Pool) PolicyRemovedVersions(name string, constraint version.Constraint) []policyRemoval {
	if p.policyRemoved == nil || p.policyRemoved.versions[name] == nil {
		return nil
	}
	versions := p.policyRemoved.versions[name]
	var result []policyRemoval
	for _, v := range versions.keyList() {
		if constraint == nil || constraint.Matches(version.NewSingle(version.OpEQ, v)) {
			reason, _ := versions.get(v)
			result = append(result, policyRemoval{v, reason})
		}
	}
	slices.SortStableFunc(result, func(a, b policyRemoval) int { return version.CompareVersions(a.Version, b.Version) })
	return result
}

// PolicyRemovalReason returns why a policy removed a version, or nil.
func (p *Pool) PolicyRemovalReason(name, normalizedVersion string) *PolicyRemovalReason {
	return p.policyRemoved.get(name, normalizedVersion)
}

// withPolicyRemovals is a pool of kept packages that carries the removals, as each pool filter builds.
func (p *Pool) withPolicyRemovals(kept []packages.Interface, removals *policyRemovals) *Pool {
	pool := newPool(kept, p.unacceptable, p.removedVersions, p.removedVersionsByPackage)
	pool.policyRemoved = removals
	return pool
}
