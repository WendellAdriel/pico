// Package audit ports Composer's Auditor: it checks packages against the dependency policies (security
// advisories, abandoned packages, filter lists and the cooldown) and reports what it found.
package audit

import (
	"fmt"
	"slices"
	"time"

	"github.com/WendellAdriel/pico/internal/advisory"
	"github.com/WendellAdriel/pico/internal/filterlist"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/policy"
)

// Output formats.
const (
	FormatTable   = "table"
	FormatPlain   = "plain"
	FormatJSON    = "json"
	FormatSummary = "summary"
)

// Formats are the accepted formats, in Composer's order.
var Formats = []string{FormatTable, FormatPlain, FormatJSON, FormatSummary}

// Exit statuses.
const (
	StatusOK     = 0
	StatusFailed = 1
)

// FormatError is getAuditFormat's error for a format not in Formats.
func FormatError(option string) error {
	return fmt.Errorf("--%s must be one of table, plain, json, summary.", option)
}

// Input is what an audit checks.
type Input struct {
	Config policy.Config
	// Repositories are searched for advisories.
	Repositories []any
	Packages     []packages.Interface
	Format       string
	// FilterLists serves the filter list entries; nil skips filter lists.
	FilterLists *filterlist.ProviderSet
	// Now is the time the cooldown counts back from; zero means the current time.
	Now time.Time
}

// Filtered is a package with the filter list entries it matched.
type Filtered struct {
	Package string
	Entries []*filterlist.Entry
}

// Cooldown is a package version still in the cooldown period.
type Cooldown struct {
	Name, PrettyVersion string
	ReleaseDate         time.Time
	AvailableIn         string
	// Source is "published-time", or "time" when only the package-supplied date was known.
	Source string
}

// Result is what an audit found.
type Result struct {
	Status int
	// AdvisoriesChecked is false when the advisories policy is set to ignore.
	AdvisoriesChecked bool
	Advisories        advisory.ByPackage
	Ignored           advisory.ByPackage
	// FailedAdvisories counts the affected packages that fail the audit.
	FailedAdvisories int
	Unreachable      []string
	Abandoned        []packages.Interface
	Filtered         []Filtered
	// FailingFiltered counts the entries of lists set to fail.
	FailingFiltered int
	Cooldown        []Cooldown
	FailingCooldown int
	// SubclassFirst writes each advisory's JSON keys in the order PHP before 8.1 casts the advisory
	// object to an array: the subclass's properties before its parent's.
	SubclassFirst bool
	// versions are the audited versions by package name, for Pico's design.
	versions map[string]string
}

// Run is the checking part of Auditor::audit.
func Run(in Input) (*Result, error) {
	config := in.Config
	r := &Result{AdvisoriesChecked: config.Advisories.Audit != policy.AuditIgnore, versions: map[string]string{}}
	for _, pkg := range in.Packages {
		if _, ok := r.versions[pkg.Name()]; !ok {
			r.versions[pkg.Name()] = pkg.PrettyVersion()
		}
	}

	ignore, ignoredSeverities := config.Advisories.IgnoreListFor(policy.OnAudit), config.Advisories.IgnoreSeverityFor(policy.OnAudit)
	var all advisory.ByPackage
	if r.AdvisoriesChecked {
		summary := in.Format == FormatSummary
		var err error
		all, r.Unreachable, err = advisory.Matching(in.Repositories, in.Packages, summary, config.IgnoreUnreachable.Audit)
		if err != nil {
			return nil, err
		}
		// Partial advisories have no CVE or remote IDs, nor severity, to match the ignore lists against.
		if summary && advisory.NeedsCompleteLoad(all, ignore, ignoredSeverities) {
			var unreachable []string
			if all, unreachable, err = advisory.Matching(in.Repositories, in.Packages, false, config.IgnoreUnreachable.Audit); err != nil {
				return nil, err
			}
			r.Unreachable = append(r.Unreachable, unreachable...)
		}
	}
	r.Advisories, r.Ignored = advisory.Process(all, ignore, ignoredSeverities)
	if config.Advisories.Audit == policy.AuditFail {
		r.FailedAdvisories = len(r.Advisories)
	}

	failingAbandoned := 0
	if config.Abandoned.Audit != policy.AuditIgnore {
		// Abandonment is per package, so aliases would only report it twice.
		var canonical []packages.Interface
		for _, pkg := range in.Packages {
			if _, ok := pkg.(*packages.Alias); !ok {
				canonical = append(canonical, pkg)
			}
		}
		r.Abandoned = advisory.FilterAbandoned(canonical, config.Abandoned.FlatIgnoreFor(policy.OnAudit))
		if config.Abandoned.Audit == policy.AuditFail {
			failingAbandoned = len(r.Abandoned)
		}
	}

	if err := r.collectFiltered(in); err != nil {
		return nil, err
	}
	r.collectCooldown(in)

	if r.FailedAdvisories > 0 || failingAbandoned > 0 || r.FailingFiltered > 0 || r.FailingCooldown > 0 {
		r.Status = StatusFailed
	}
	return r, nil
}

func (r *Result) collectFiltered(in Input) error {
	active := in.Config.ActiveAuditFilterLists()
	if in.FilterLists == nil || len(active) == 0 {
		return nil
	}
	var names, failing []string
	for _, list := range active {
		names = append(names, list.Name)
		if list.Audit == policy.AuditFail {
			failing = append(failing, list.Name)
		}
	}
	m, unreachable, err := filterlist.Collect(in.Packages, in.FilterLists, names, in.Config.IgnoreUnreachable.Audit)
	if err != nil {
		return err
	}
	r.Unreachable = append(r.Unreachable, unreachable...)
	for _, pkg := range in.Packages {
		for _, entry := range filterlist.MatchingAuditEntries(pkg, m, in.Config) {
			i := slices.IndexFunc(r.Filtered, func(f Filtered) bool { return f.Package == pkg.Name() })
			if i < 0 {
				r.Filtered = append(r.Filtered, Filtered{Package: pkg.Name()})
				i = len(r.Filtered) - 1
			}
			// An alias can match the same entry as the package it aliases.
			if slices.Contains(r.Filtered[i].Entries, entry) {
				continue
			}
			r.Filtered[i].Entries = append(r.Filtered[i].Entries, entry)
			if slices.Contains(failing, entry.List) {
				r.FailingFiltered++
			}
		}
	}
	return nil
}

// collectCooldown is CooldownAuditor::collect, skipping what the cooldown pool filter would keep.
func (r *Result) collectCooldown(in Input) {
	list := in.Config.Cooldown
	if list.Audit == policy.AuditIgnore || !list.HasCooldown() {
		return
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	for _, pkg := range in.Packages {
		if alias, ok := pkg.(*packages.Alias); ok {
			pkg = alias.AliasOf()
		}
		data := pkg.Data()
		if data.Kind == packages.KindRoot || packages.IsPlatformPackage(pkg.Name()) || pkg.IsDev() ||
			list.CooldownIgnored(pkg.Name(), pkg.Version(), policy.OnAudit) {
			continue
		}
		date, source := data.PublishedDate, "published-time"
		if date == nil {
			date, source = data.ReleaseDate, "time"
		}
		if date == nil || !list.WithinCooldown(*date, now) {
			continue
		}
		entry := Cooldown{Name: pkg.Name(), PrettyVersion: pkg.PrettyVersion(), ReleaseDate: *date,
			AvailableIn: list.TimeUntilAvailable(*date, now, false), Source: source}
		// Keyed by name, as Composer's result array is.
		if i := slices.IndexFunc(r.Cooldown, func(c Cooldown) bool { return c.Name == entry.Name }); i >= 0 {
			r.Cooldown[i] = entry
			continue
		}
		r.Cooldown = append(r.Cooldown, entry)
	}
	if list.Audit == policy.AuditFail {
		r.FailingCooldown = len(r.Cooldown)
	}
}
