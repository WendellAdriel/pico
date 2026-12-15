package audit

import (
	"fmt"
	"strings"

	"github.com/WendellAdriel/pico/internal/advisory"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Writer is where Composer's audit text goes: stdout and stderr lines, both written through the formatter.
type Writer interface {
	Write(message string)
	WriteError(message string)
}

// sanitized writes as ConsoleIO does, without control characters.
type sanitized struct{ w Writer }

func (s sanitized) Write(message string)      { s.w.Write(ui.Sanitize(message)) }
func (s sanitized) WriteError(message string) { s.w.WriteError(ui.Sanitize(message)) }

// JSON is the json format's document.
func (r *Result) JSON() (string, error) {
	doc := phpjson.NewArray()
	// An empty list would read as "checked, nothing found".
	if r.AdvisoriesChecked {
		doc.SetString("advisories", advisoriesJSON(r.Advisories, r.SubclassFirst))
	}
	if len(r.Ignored) > 0 {
		doc.SetString("ignored-advisories", advisoriesJSON(r.Ignored, r.SubclassFirst))
	}
	if len(r.Unreachable) > 0 {
		list := phpjson.NewArray()
		for _, message := range r.Unreachable {
			list.Append(message)
		}
		doc.SetString("unreachable-repositories", list)
	}
	abandoned := phpjson.NewArray()
	for _, pkg := range r.Abandoned {
		var replacement any
		if name, ok := replacementOf(pkg); ok {
			replacement = name
		}
		abandoned.SetString(pkg.PrettyName(), replacement)
	}
	doc.SetString("abandoned", abandoned)
	filter := phpjson.NewArray()
	for _, f := range r.Filtered {
		entries := phpjson.NewArray()
		for _, e := range f.Entries {
			entry := phpjson.NewArray()
			entry.SetString("packageName", e.PackageName)
			entry.SetString("listName", e.List)
			entry.SetString("constraint", e.Constraint.PrettyString())
			entry.SetString("url", phpjson.Nullable(e.URL))
			entry.SetString("reason", phpjson.Nullable(e.Reason))
			entry.SetString("id", phpjson.Nullable(e.ID))
			entry.SetString("source", phpjson.Nullable(e.Source))
			entries.Append(entry)
		}
		filter.SetString(f.Package, entries)
	}
	doc.SetString("filter", filter)
	cooldown := phpjson.NewArray()
	for _, c := range r.Cooldown {
		entry := phpjson.NewArray()
		entry.SetString("prettyVersion", c.PrettyVersion)
		entry.SetString("releaseDate", packages.FormatDate(c.ReleaseDate))
		entry.SetString("availableIn", c.AvailableIn)
		entry.SetString("source", c.Source)
		cooldown.SetString(c.Name, entry)
	}
	doc.SetString("cooldown", cooldown)
	return jsonfile.Encode(doc, jsonfile.DefaultIndent)
}

func advisoriesJSON(by advisory.ByPackage, subclassFirst bool) *phpjson.Array {
	doc := phpjson.NewArray()
	for _, p := range by {
		list := phpjson.NewArray()
		for _, a := range p.Advisories {
			entry := phpjson.NewArray()
			// PartialSecurityAdvisory's properties, which SecurityAdvisory and IgnoredSecurityAdvisory extend.
			partial := func() {
				entry.SetString("advisoryId", a.ID)
				entry.SetString("packageName", a.PackageName)
				entry.SetString("affectedVersions", a.Affected.PrettyString())
			}
			if !a.Complete || !subclassFirst {
				partial()
			}
			if a.Complete {
				ignoreReason := a.Ignored && a.IgnoreReason != nil
				if ignoreReason && subclassFirst {
					entry.SetString("ignoreReason", *a.IgnoreReason)
				}
				entry.SetString("title", a.Title)
				entry.SetString("cve", phpjson.Nullable(a.CVE))
				entry.SetString("link", phpjson.Nullable(a.Link))
				entry.SetString("reportedAt", packages.FormatDate(a.ReportedAt))
				sources := phpjson.NewArray()
				for _, s := range a.Sources {
					source := phpjson.NewArray()
					source.SetString("name", s.Name)
					source.SetString("remoteId", s.RemoteID)
					sources.Append(source)
				}
				entry.SetString("sources", sources)
				entry.SetString("severity", phpjson.Nullable(a.Severity))
				if subclassFirst {
					partial()
				} else if ignoreReason {
					entry.SetString("ignoreReason", *a.IgnoreReason)
				}
			}
			list.Append(entry)
		}
		doc.SetString(p.Name, list)
	}
	return doc
}

func replacementOf(pkg packages.Interface) (string, bool) {
	if complete, ok := pkg.(*packages.Package); ok {
		return complete.ReplacementPackage()
	}
	return "", false
}

// WriteComposer writes the result in a text format as Auditor::audit does. warningOnly styles failing
// advisories as warnings, as the install and update audits do.
func (r *Result) WriteComposer(w Writer, format string, warningOnly bool) {
	out := sanitized{w}
	punctuation := ":"
	if format == FormatSummary {
		punctuation = "."
	}
	tag := "warning"
	if !warningOnly && r.FailedAdvisories > 0 {
		tag = "error"
	}
	if len(r.Advisories) > 0 || len(r.Ignored) > 0 {
		passes := []struct {
			advisories advisory.ByPackage
			open       string
			close      string
			what       string
		}{
			{r.Ignored, "<info>", "</info>", "ignored security vulnerability"},
			{r.Advisories, "<" + tag + ">", "</" + tag + ">", "security vulnerability"},
		}
		for _, pass := range passes {
			if len(pass.advisories) == 0 {
				continue
			}
			total := pass.advisories.Count()
			out.Write(fmt.Sprintf("%sFound %d %s advisor%s affecting %d package%s%s%s", pass.open, total, pass.what,
				plural(total, "y", "ies"), len(pass.advisories), plural(len(pass.advisories), "", "s"), punctuation, pass.close))
			writeAdvisories(out, pass.advisories, format)
		}
		if format == FormatSummary {
			out.Write(`Run "composer audit" for a full list of advisories.`)
		}
	} else if r.AdvisoriesChecked {
		out.Write("<info>No security vulnerability advisories found.</info>")
	}

	if len(r.Unreachable) > 0 {
		out.WriteError(composerUnreachableHeading)
		for _, message := range r.Unreachable {
			out.WriteError("  - " + message)
		}
	}

	if len(r.Abandoned) > 0 && format != FormatSummary {
		writeAbandoned(out, r.Abandoned, format)
	}

	if len(r.Filtered) > 0 {
		style := "warning"
		if r.FailingFiltered > 0 {
			style = "error"
		}
		out.Write(fmt.Sprintf("<%s>Found %d package%s matching filters%s</%s>", style, len(r.Filtered), plural(len(r.Filtered), "", "s"), punctuation, style))
		if format != FormatSummary {
			writeFiltered(out, r.Filtered, format)
		}
	}

	if len(r.Cooldown) > 0 {
		style := "warning"
		if r.FailingCooldown > 0 {
			style = "error"
		}
		out.Write(fmt.Sprintf(`<%s>Found %d package%s still in the cooldown period configured in "policy.cooldown"%s</%s>`,
			style, len(r.Cooldown), plural(len(r.Cooldown), "", "s"), punctuation, style))
		if format != FormatSummary {
			for _, c := range r.Cooldown {
				out.Write(fmt.Sprintf("  - %s (%s) published %s, available in %s", c.Name, c.PrettyVersion, packages.FormatDate(c.ReleaseDate), c.AvailableIn))
				if c.Source == "time" {
					out.Write("    The cooldown policy relied on the package-supplied time field because the repository provides no published-time.")
				}
			}
		}
	}
}

const (
	composerUnreachableHeading = "<warning>The following repositories were unreachable:</warning>"
	composerAbandonedHeading   = "<error>Found %d abandoned package%s:</error>"
)

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func writeAdvisories(out Writer, by advisory.ByPackage, format string) {
	switch format {
	case FormatTable:
		for _, p := range by {
			for _, a := range p.Advisories {
				fields := advisoryFields(a)
				table := ui.SymfonyTable{Horizontal: true, ColumnWidths: map[int]int{1: 80}, ColumnMaxWidths: map[int]int{1: 80}}
				row := make([]string, len(fields))
				for i, f := range fields {
					table.Headers = append(table.Headers, f[0])
					row[i] = ui.Sanitize(f[1])
				}
				table.Rows = [][]string{row}
				for _, line := range table.Render() {
					out.Write(line)
				}
			}
		}
	case FormatPlain:
		first := true
		for _, p := range by {
			for _, a := range p.Advisories {
				if !first {
					out.Write("--------")
				}
				for _, f := range advisoryFields(a) {
					value := f[1]
					if f[0] == "Title" || f[0] == "Affected versions" {
						value = ui.Escape(value)
					}
					out.Write(f[0] + ": " + value)
				}
				first = false
			}
		}
	}
}

// advisoryFields is getAdvisoryFields: labels and values, with the IDs and links as hyperlinks.
func advisoryFields(a *advisory.Advisory) [][2]string {
	id := a.ID
	if strings.HasPrefix(id, "PKSA-") {
		id = "<href=https://packagist.org/security-advisories/" + a.ID + ">" + a.ID + "</>"
	}
	if !a.Complete {
		return [][2]string{{"Package", a.PackageName}, {"Advisory ID", id}, {"Affected versions", a.Affected.PrettyString()}}
	}
	severity, cve, url := "", "NO CVE", ""
	if a.Severity != nil {
		severity = *a.Severity
	}
	if a.CVE != nil {
		cve = "<href=https://www.cve.org/CVERecord?id=" + *a.CVE + ">" + *a.CVE + "</>"
	}
	if a.Link != nil {
		url = "<href=" + ui.Escape(*a.Link) + ">" + ui.Escape(*a.Link) + "</>"
	}
	fields := [][2]string{
		{"Package", a.PackageName}, {"Severity", severity}, {"Advisory ID", id}, {"CVE", cve}, {"Title", a.Title},
		{"URL", url}, {"Affected versions", a.Affected.PrettyString()}, {"Reported at", packages.FormatDate(a.ReportedAt)},
	}
	if a.Ignored {
		reason := "None specified"
		if a.IgnoreReason != nil {
			reason = *a.IgnoreReason
		}
		fields = append(fields, [2]string{"Ignore reason", reason})
	}
	return fields
}

func writeAbandoned(out Writer, abandoned []packages.Interface, format string) {
	out.Write(fmt.Sprintf(composerAbandonedHeading, len(abandoned), plural(len(abandoned), "", "s")))
	if format == FormatPlain {
		for _, pkg := range abandoned {
			replacement := "No replacement was suggested"
			if name, ok := replacementOf(pkg); ok {
				replacement = "Use " + ui.Escape(name) + " instead"
			}
			out.Write(fmt.Sprintf("%s is abandoned. %s.", nameWithLink(pkg), replacement))
		}
		return
	}
	table := ui.SymfonyTable{Headers: []string{"Abandoned Package", "Suggested Replacement"}, ColumnWidths: map[int]int{1: 80}, ColumnMaxWidths: map[int]int{1: 80}}
	for _, pkg := range abandoned {
		replacement := "none"
		if name, ok := replacementOf(pkg); ok {
			replacement = ui.Escape(name)
		}
		table.Rows = append(table.Rows, []string{ui.Sanitize(nameWithLink(pkg)), ui.Sanitize(replacement)})
	}
	for _, line := range table.Render() {
		out.Write(line)
	}
}

func nameWithLink(pkg packages.Interface) string {
	if url := packages.ViewSourceOrHomepageURL(pkg); url != nil {
		return "<href=" + ui.Escape(*url) + ">" + pkg.PrettyName() + "</>"
	}
	return pkg.PrettyName()
}

func writeFiltered(out Writer, filtered []Filtered, format string) {
	if format == FormatPlain {
		for _, f := range filtered {
			for _, e := range f.Entries {
				parts := []string{e.PackageName + ` matched dependency policy "` + e.List + `"`}
				if e.Reason != nil {
					parts = append(parts, "Reason: "+*e.Reason)
				}
				if e.URL != nil {
					parts = append(parts, "URL: "+*e.URL)
				}
				if e.Source != nil {
					parts = append(parts, "Source: "+*e.Source)
				}
				out.Write(strings.Join(parts, ". ") + ".")
			}
		}
		return
	}
	table := ui.SymfonyTable{Headers: []string{"Package", "Versions", "List", "URL", "Reason", "ID", "Source"}, ColumnMaxWidths: map[int]int{4: 40}}
	for _, f := range filtered {
		for _, e := range f.Entries {
			row := []string{e.PackageName, e.Constraint.PrettyString(), e.List, phpjson.Deref(e.URL), phpjson.Deref(e.Reason), phpjson.Deref(e.ID), phpjson.Deref(e.Source)}
			for i := range row {
				row[i] = ui.Sanitize(row[i])
			}
			table.Rows = append(table.Rows, row)
		}
	}
	for _, line := range table.Render() {
		out.Write(line)
	}
}

// Empty reports whether the audit found nothing to show.
func (r *Result) Empty() bool {
	return len(r.Advisories) == 0 && len(r.Ignored) == 0 && len(r.Abandoned) == 0 && len(r.Filtered) == 0 &&
		len(r.Cooldown) == 0 && len(r.Unreachable) == 0
}

// versionOf is the audited version of a package, or "".
func (r *Result) versionOf(name string) string { return r.versions[name] }
