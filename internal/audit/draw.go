package audit

import (
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/advisory"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Draw writes the result in Pico's design: a card per vulnerable package with a divider between its
// advisories, cards for ignored, abandoned, filtered and cooling-down packages, then a summary card. The
// summary format writes the counts alone.
func (r *Result) Draw(io *ui.IO, format string, warningOnly bool) {
	if len(r.Unreachable) > 0 {
		io.Notify(ui.Normal, unreachableNotice(r.Unreachable))
	}
	failing := !warningOnly && r.FailedAdvisories > 0
	counts := r.counts(failing)
	if format == FormatSummary {
		summary := strings.Join(counts, " · ")
		if summary == "" {
			summary = "<pico-success>nothing found</pico-success>"
		}
		lines := []string{"", " <pico-heading>Audit</pico-heading>  " + summary}
		if len(counts) > 0 {
			lines = append(lines, "  <pico-muted>Run</pico-muted> <pico-name>pico audit</pico-name> <pico-muted>for the details.</pico-muted>")
		}
		writeLines(io, asciiDots(io, lines))
		return
	}

	width := io.Width
	if width <= 0 {
		width = 80
	}
	// room is a wide card's inside, which Card.Render sets the same way.
	room := max(width-len(ui.Indent)-4, 20)
	var cards []ui.Card
	tone := ui.ToneWarning
	if failing {
		tone = ui.ToneError
	}
	for _, p := range r.Advisories {
		cards = append(cards, r.advisoryCard(p, tone, "advisory", "advisories", room))
	}
	for _, p := range r.Ignored {
		cards = append(cards, r.advisoryCard(p, ui.ToneNote, "ignored advisory", "ignored advisories", room))
	}
	if len(r.Abandoned) > 0 {
		var body []string
		for _, pkg := range r.Abandoned {
			detail := "no replacement suggested"
			if name, ok := replacementOf(pkg); ok {
				detail = "use " + name + " instead"
			}
			body = append(body, r.name(pkg.PrettyName())+"  <pico-muted>"+ui.Escape(detail)+"</pico-muted>")
		}
		cards = append(cards, ui.Card{Tone: ui.ToneWarning, Title: count(len(r.Abandoned), "abandoned package", "abandoned packages"), Body: body, Wide: true})
	}
	if len(r.Filtered) > 0 {
		var body []string
		for _, f := range r.Filtered {
			for _, e := range f.Entries {
				if len(body) > 0 {
					body = append(body, ui.Divider)
				}
				detail := `policy "` + e.List + `"`
				if e.Reason != nil && *e.Reason != "" {
					detail += " · " + ui.Sanitize(*e.Reason)
				}
				body = append(body, r.name(f.Package)+"  <pico-muted>"+ui.Escape(detail)+"</pico-muted>")
				if e.URL != nil && *e.URL != "" {
					body = append(body, link(*e.URL))
				}
			}
		}
		cards = append(cards, ui.Card{Tone: toneFor(r.FailingFiltered > 0), Title: count(len(r.Filtered), "package matches", "packages match") + " a policy", Body: body, Wide: true})
	}
	if len(r.Cooldown) > 0 {
		var body []string
		for _, c := range r.Cooldown {
			detail := "published " + c.ReleaseDate.UTC().Format(time.DateOnly) + ", available in " + c.AvailableIn
			if c.Source == "time" {
				detail += " (package-supplied time)"
			}
			body = append(body, r.name(c.Name)+"  <pico-muted>"+ui.Escape(detail)+"</pico-muted>")
		}
		cards = append(cards, ui.Card{Tone: toneFor(r.FailingCooldown > 0), Title: count(len(r.Cooldown), "package", "packages") + " in cooldown", Body: body, Wide: true})
	}
	if len(counts) == 0 {
		cards = append(cards, r.summaryCard())
	}
	for _, card := range cards {
		if io.ASCII {
			card.Title = strings.ReplaceAll(card.Title, "·", "-")
			card.Body = asciiDots(io, card.Body)
		}
		io.Write("")
		io.WriteRaw(card.Render(width, io.ASCII, io.OutDecorated) + "\n")
	}
	if len(counts) == 0 {
		return
	}
	// Decision 0016: the counts close the report as a summary line, and the update that may help as a card.
	io.Write("")
	var summary []string
	for _, line := range fitParts(counts, "  <pico-muted>·</pico-muted>  ", width-len(ui.Indent)-1) {
		summary = append(summary, ui.Indent+line)
	}
	writeLines(io, asciiDots(io, summary))
	if try := r.updateCard(failing); try != nil {
		io.Write("")
		io.WriteRaw(try.Render(width, io.ASCII, io.OutDecorated) + "\n")
	}
}

// updateCard names the update that may fix the advisories, or is nil when none is found.
func (r *Result) updateCard(failing bool) *ui.Card {
	if len(r.Advisories) == 0 {
		return nil
	}
	names := make([]string, 0, len(r.Advisories))
	for _, p := range r.Advisories {
		names = append(names, ui.Escape(p.Name))
	}
	return &ui.Card{Tone: toneFor(failing), Title: "Update the affected packages", Try: []string{"pico update " + strings.Join(names, " ")}}
}

// counts are the summary's parts, styled by whether each one fails the audit.
func (r *Result) counts(failing bool) []string {
	var counts []string
	if n := r.Advisories.Count(); n > 0 {
		style := styleFor(failing)
		counts = append(counts, "<"+style+">"+count(n, "advisory", "advisories")+" in "+count(len(r.Advisories), "package", "packages")+"</"+style+">")
	}
	if n := r.Ignored.Count(); n > 0 {
		counts = append(counts, count(n, "ignored advisory", "ignored advisories"))
	}
	if len(r.Abandoned) > 0 {
		counts = append(counts, "<pico-warning>"+strconv.Itoa(len(r.Abandoned))+" abandoned</pico-warning>")
	}
	if len(r.Filtered) > 0 {
		style := styleFor(r.FailingFiltered > 0)
		counts = append(counts, "<"+style+">"+count(len(r.Filtered), "package", "packages")+" matching filters</"+style+">")
	}
	if len(r.Cooldown) > 0 {
		style := styleFor(r.FailingCooldown > 0)
		counts = append(counts, "<"+style+">"+strconv.Itoa(len(r.Cooldown))+" in cooldown</"+style+">")
	}
	return counts
}

// summaryCard closes an audit that found nothing.
func (r *Result) summaryCard() ui.Card {
	if !r.AdvisoriesChecked {
		return ui.Card{Tone: ui.ToneNote, Title: "Audit had nothing to check", Wide: true}
	}
	return ui.Card{Tone: ui.ToneSuccess, Title: "Audit found nothing", Body: []string{"No advisories affect the audited packages."}, Wide: true}
}

// advisoryCard is a package's card: each advisory's severity and title, a muted line with its ID, CVE,
// affected versions and date, and its link, with a divider between advisories.
func (r *Result) advisoryCard(p advisory.Package, tone ui.Tone, one, many string, room int) ui.Card {
	severityWidth := 0
	for _, a := range p.Advisories {
		severityWidth = max(severityWidth, ui.MBStrWidth(severityOf(a)))
	}
	body := strings.Repeat(" ", severityWidth+2)
	var lines []string
	for i, a := range p.Advisories {
		if i > 0 {
			lines = append(lines, ui.Divider)
		}
		severity := severityOf(a)
		title := a.ID
		if a.Complete {
			title = a.Title
		}
		for j, part := range wrap(ui.Sanitize(title), room-len(body)) {
			prefix := body
			if j == 0 {
				prefix = severityTag(severity) + strings.Repeat(" ", severityWidth-ui.MBStrWidth(severity)+2)
			}
			lines = append(lines, prefix+"<pico-heading>"+ui.Escape(part)+"</pico-heading>")
		}
		for _, line := range fitParts(advisoryDetails(a), " <pico-muted>·</pico-muted> ", room-len(body)) {
			lines = append(lines, body+line)
		}
		if a.Complete && a.Link != nil && *a.Link != "" {
			lines = append(lines, body+link(*a.Link))
		}
	}
	title := ui.Escape(p.Name)
	if v := r.versionOf(strings.ToLower(p.Name)); v != "" {
		title += " " + ui.Escape(v)
	}
	return ui.Card{Tone: tone, Title: title + " · " + count(len(p.Advisories), one, many), Body: lines, Wide: true}
}

// fitParts joins styled parts with sep into lines of at most width columns, starting a line between
// parts rather than inside one.
func fitParts(parts []string, sep string, width int) []string {
	var lines []string
	line := ""
	for _, part := range parts {
		switch {
		case line == "":
			line = part
		case plainWidth(line+sep+part) <= width:
			line += sep + part
		default:
			lines = append(lines, line)
			line = part
		}
	}
	return append(lines, line)
}

func plainWidth(markup string) int { return ansi.StringWidth(ui.Format(markup, false)) }

func toneFor(failing bool) ui.Tone {
	if failing {
		return ui.ToneError
	}
	return ui.ToneWarning
}

func asciiDots(io *ui.IO, lines []string) []string {
	if !io.ASCII {
		return lines
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = strings.ReplaceAll(line, "·", "-")
	}
	return out
}

// advisoryDetails is the muted line under an advisory's title.
func advisoryDetails(a *advisory.Advisory) []string {
	var details []string
	if a.Complete {
		details = append(details, advisoryID(a))
		if a.CVE != nil {
			details = append(details, "<href=https://www.cve.org/CVERecord?id="+ui.Escape(*a.CVE)+"><pico-muted>"+ui.Escape(*a.CVE)+"</pico-muted></>")
		}
	}
	details = append(details, "<pico-muted>affects "+ui.Escape(a.Affected.PrettyString())+"</pico-muted>")
	if a.Complete && !a.ReportedAt.IsZero() {
		details = append(details, "<pico-muted>"+a.ReportedAt.UTC().Format(time.DateOnly)+"</pico-muted>")
	}
	if a.Ignored {
		reason := "ignored"
		if a.IgnoreReason != nil {
			reason = "ignored: " + *a.IgnoreReason
		}
		details = append(details, "<pico-muted>"+ui.Escape(ui.Sanitize(reason))+"</pico-muted>")
	}
	return details
}

func severityOf(a *advisory.Advisory) string {
	if a.Complete && a.Severity != nil && *a.Severity != "" {
		return ui.Sanitize(*a.Severity)
	}
	return "unknown"
}

func link(url string) string {
	return "<href=" + ui.Escape(url) + "><pico-muted>" + ui.Escape(ui.Sanitize(url)) + "</pico-muted></>"
}

// wrap splits plain text into lines of at most width columns. Too narrow a width keeps one line.
func wrap(text string, width int) []string {
	if width < 20 {
		return []string{text}
	}
	return strings.Split(ansi.Wrap(text, width, ""), "\n")
}

func advisoryID(a *advisory.Advisory) string {
	if strings.HasPrefix(a.ID, "PKSA-") {
		return "<href=https://packagist.org/security-advisories/" + a.ID + "><pico-muted>" + a.ID + "</pico-muted></>"
	}
	return "<pico-muted>" + ui.Escape(a.ID) + "</pico-muted>"
}

func severityTag(severity string) string {
	style := "pico-muted"
	switch strings.ToLower(severity) {
	case "critical", "high":
		style = "pico-danger"
	case "medium":
		style = "pico-warning"
	}
	return "<" + style + ">" + ui.Escape(ui.Sanitize(severity)) + "</" + style + ">"
}

// name is the package name with its audited version.
func (r *Result) name(pkg string) string {
	name := "<pico-name>" + ui.Escape(pkg) + "</pico-name>"
	if v := r.versionOf(strings.ToLower(pkg)); v != "" {
		name += " <pico-muted>" + ui.Escape(v) + "</pico-muted>"
	}
	return name
}

func styleFor(failing bool) string {
	if failing {
		return "pico-danger"
	}
	return "pico-warning"
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

func writeLines(io *ui.IO, lines []string) {
	for _, line := range lines {
		io.Write(line)
	}
}

// unreachableNotice warns that some sources could not be read, so the audit may miss findings.
func unreachableNotice(unreachable []string) ui.Notice {
	composer := []string{composerUnreachableHeading}
	for _, message := range unreachable {
		composer = append(composer, "  - "+message)
	}
	return ui.Warning(strings.Join(composer, "\n"), "Some sources were unreachable",
		append([]string{"The audit may miss findings from:"}, unreachable...)...)
}
