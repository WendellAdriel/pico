package advisory

import (
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/policy"
)

// NeedsCompleteLoad is Auditor::needsCompleteAdvisoryLoad: partial advisories carry no CVE or remote IDs
// and no severity, so ignoring anything but PKSA IDs, or any severity, needs the complete ones.
func NeedsCompleteLoad(advisories ByPackage, ignore, ignoredSeverities []policy.Reason) bool {
	if len(advisories) == 0 {
		return false
	}
	partial := slices.ContainsFunc(advisories, func(p Package) bool {
		return slices.ContainsFunc(p.Advisories, func(a *Advisory) bool { return !a.Complete })
	})
	if !partial {
		return false
	}
	if len(ignoredSeverities) > 0 {
		return true
	}
	return slices.ContainsFunc(ignore, func(r policy.Reason) bool { return !strings.HasPrefix(r.Key, "PKSA-") })
}

// Process is Auditor::processAdvisories: it splits advisories into active and ignored ones.
func Process(all ByPackage, ignore, ignoredSeverities []policy.Reason) (active, ignored ByPackage) {
	if len(ignore) == 0 && len(ignoredSeverities) == 0 {
		return all, nil
	}
	lookup := func(reasons []policy.Reason, key string) (*string, bool) {
		i := slices.IndexFunc(reasons, func(r policy.Reason) bool { return r.Key == key })
		if i < 0 {
			return nil, false
		}
		if !reasons[i].Set {
			return nil, true
		}
		return &reasons[i].Text, true
	}
	// Like Composer, a reason found earlier carries over to an advisory that is ignored without one.
	var reason *string
	for _, p := range all {
		for _, a := range p.Advisories {
			isActive := true
			if r, ok := lookup(ignore, p.Name); ok {
				isActive, reason = false, r
			}
			if r, ok := lookup(ignore, a.ID); ok {
				isActive, reason = false, r
			}
			if a.Complete {
				if a.Severity != nil {
					if r, ok := lookup(ignoredSeverities, *a.Severity); ok {
						isActive, reason = false, r
						if r == nil {
							text := *a.Severity + " severity is ignored"
							reason = &text
						}
					}
				}
				if a.CVE != nil {
					if r, ok := lookup(ignore, *a.CVE); ok {
						isActive, reason = false, r
					}
				}
				for _, source := range a.Sources {
					if r, ok := lookup(ignore, source.RemoteID); ok {
						isActive, reason = false, r
						break
					}
				}
			}
			if isActive {
				active = active.Add(p.Name, a)
				continue
			}
			if a.Complete {
				copied := *a
				copied.Ignored, copied.IgnoreReason = true, reason
				a = &copied
			}
			ignored = ignored.Add(p.Name, a)
		}
	}
	return active, ignored
}

// FilterAbandoned is Auditor::filterAbandonedPackages: the abandoned packages no ignore pattern names.
func FilterAbandoned(pkgs []packages.Interface, ignore []policy.Reason) []packages.Interface {
	var names []string
	for _, r := range ignore {
		names = append(names, r.Key)
	}
	var abandoned []packages.Interface
	for _, pkg := range pkgs {
		data := pkg.Data()
		if data.Kind != packages.KindComplete && data.Kind != packages.KindRoot || !data.IsAbandoned() {
			continue
		}
		if len(names) > 0 && packages.NamesToRegexp(names).MatchString(pkg.Name()) {
			continue
		}
		abandoned = append(abandoned, pkg)
	}
	return abandoned
}
