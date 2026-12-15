package audit

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/advisory"
	"github.com/WendellAdriel/pico/internal/filterlist"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

func ptr(s string) *string { return &s }

func TestDrawCardsEachPackageAndSummarizes(t *testing.T) {
	high := &advisory.Advisory{PackageName: "acme/lib", ID: "PKSA-1", Affected: &version.MatchAll{}, Complete: true,
		Title: "A long title that does not fit in a terminal of this width at all", Severity: ptr("high"), CVE: ptr("CVE-1"),
		Link: ptr("https://x"), ReportedAt: time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)}
	low := &advisory.Advisory{PackageName: "acme/lib", ID: "GHSA-4", Affected: &version.MatchAll{}, Complete: true, Title: "Minor", Severity: ptr("low")}
	partial := &advisory.Advisory{PackageName: "acme/dep", ID: "GHSA-2", Affected: &version.MatchAll{}}
	ignored := &advisory.Advisory{PackageName: "acme/dep", ID: "PKSA-3", Affected: &version.MatchAll{}, Complete: true,
		Title: "Ignored", Ignored: true, IgnoreReason: ptr("not used")}
	r := &Result{
		AdvisoriesChecked: true, FailedAdvisories: 3,
		Advisories:      advisory.ByPackage{}.Add("acme/lib", high).Add("acme/lib", low).Add("acme/dep", partial),
		Ignored:         advisory.ByPackage{}.Add("acme/dep", ignored),
		Filtered:        []Filtered{{Package: "acme/evil", Entries: []*filterlist.Entry{{PackageName: "acme/evil", List: "malware", Reason: ptr("Steals keys"), URL: ptr("https://y")}}}},
		FailingFiltered: 1,
		Cooldown:        []Cooldown{{Name: "acme/new", PrettyVersion: "2.0.0", ReleaseDate: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), AvailableIn: "3 days", Source: "time"}},
		versions:        map[string]string{"acme/lib": "1.0.0", "acme/dep": "1.2.0", "acme/evil": "0.1.0", "acme/new": "2.0.0"},
	}
	var out strings.Builder
	io := testIO(&out, 70)
	r.Draw(io, FormatTable, false)
	want := `
  ╭─ ✗ acme/lib 1.0.0 · 2 advisories ────────────────────────────────╮
  │ high  A long title that does not fit in a terminal of this width │
  │       at all                                                     │
  │       PKSA-1 · CVE-1 · affects * · 2026-03-04                    │
  │       https://x                                                  │
  ├──────────────────────────────────────────────────────────────────┤
  │ low   Minor                                                      │
  │       GHSA-4 · affects *                                         │
  ╰──────────────────────────────────────────────────────────────────╯

  ╭─ ✗ acme/dep 1.2.0 · 1 advisory ──────────────────────────────────╮
  │ unknown  GHSA-2                                                  │
  │          affects *                                               │
  ╰──────────────────────────────────────────────────────────────────╯

  ╭─ i acme/dep 1.2.0 · 1 ignored advisory ──────────────────────────╮
  │ unknown  Ignored                                                 │
  │          PKSA-3 · affects * · ignored: not used                  │
  ╰──────────────────────────────────────────────────────────────────╯

  ╭─ ✗ 1 package matches a policy ───────────────────────────────────╮
  │ acme/evil 0.1.0  policy "malware" · Steals keys                  │
  │ https://y                                                        │
  ╰──────────────────────────────────────────────────────────────────╯

  ╭─ ! 1 package in cooldown ────────────────────────────────────────╮
  │ acme/new 2.0.0  published 2026-01-02, available in 3 days        │
  │ (package-supplied time)                                          │
  ╰──────────────────────────────────────────────────────────────────╯

  3 advisories in 2 packages  ·  1 ignored advisory
  1 package matching filters  ·  1 in cooldown

  ╭─ ✗ Update the affected packages ──╮
  │ Try                               │
  │ › pico update acme/lib acme/dep   │
  ╰───────────────────────────────────╯
`
	if got := ansi.Strip(out.String()); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}

	out.Reset()
	r.Draw(io, FormatSummary, true)
	if got := ansi.Strip(out.String()); !strings.HasPrefix(got, "\n Audit  3 advisories") || !strings.HasSuffix(got, "Run pico audit for the details.\n") {
		t.Errorf("summary:\n%s", got)
	}
}

func testIO(out *strings.Builder, width int) *ui.IO {
	return &ui.IO{Out: out, OutDecorated: true, Verbosity: ui.Normal, Width: width}
}

// PHP before 8.1 casts an object to an array with the subclass's properties first, so Composer's
// SecurityAdvisory JSON starts with title and ends with PartialSecurityAdvisory's three keys.
func TestJSONKeyOrderFollowsThePHPVersion(t *testing.T) {
	complete := &advisory.Advisory{PackageName: "acme/lib", ID: "PKSA-1", Affected: &version.MatchAll{}, Complete: true, Title: "T"}
	ignored := &advisory.Advisory{PackageName: "acme/lib", ID: "PKSA-2", Affected: &version.MatchAll{}, Complete: true, Title: "I",
		Ignored: true, IgnoreReason: ptr("unused")}
	partial := &advisory.Advisory{PackageName: "acme/dep", ID: "GHSA-3", Affected: &version.MatchAll{}}
	keys := func(subclassFirst bool, a *advisory.Advisory) []string {
		r := &Result{AdvisoriesChecked: true, Advisories: advisory.ByPackage{}.Add(a.PackageName, a), SubclassFirst: subclassFirst}
		encoded, err := r.JSON()
		if err != nil {
			t.Fatal(err)
		}
		var found []string
		for _, line := range strings.Split(encoded, "\n") {
			if strings.HasPrefix(line, "                \"") {
				found = append(found, strings.SplitN(strings.TrimSpace(line), "\"", 3)[1])
			}
		}
		return found
	}
	for _, c := range []struct {
		name          string
		subclassFirst bool
		advisory      *advisory.Advisory
		want          string
	}{
		{"8.1 complete", false, complete, "advisoryId packageName affectedVersions title cve link reportedAt sources severity"},
		{"7.2 complete", true, complete, "title cve link reportedAt sources severity advisoryId packageName affectedVersions"},
		{"8.1 ignored", false, ignored, "advisoryId packageName affectedVersions title cve link reportedAt sources severity ignoreReason"},
		{"7.2 ignored", true, ignored, "ignoreReason title cve link reportedAt sources severity advisoryId packageName affectedVersions"},
		{"7.2 partial", true, partial, "advisoryId packageName affectedVersions"},
	} {
		if got := strings.Join(keys(c.subclassFirst, c.advisory), " "); got != c.want {
			t.Errorf("%s: keys %q, want %q", c.name, got, c.want)
		}
	}
}
