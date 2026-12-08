package cli

import (
	"fmt"
	"strings"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Status exit codes, added together as StatusCommand::EXIT_CODE_* are.
const (
	statusChanged  = 1
	statusUnpushed = 2
	statusVersions = 4
)

// runStatus is StatusCommand::execute: pre-status-cmd, the list of locally modified packages, then
// post-status-cmd.
func runStatus(c *Context) error {
	io := c.IO
	io.Wording = PicoWording
	var view *reportView
	if drawsReports(io) {
		view = startReport(c, "status", "")
	}
	p, err := c.loadProject("status", false, nil)
	if err != nil {
		return err
	}
	if err := c.commandEvent(p); err != nil {
		return err
	}
	if err := p.DispatchScript("pre-status-cmd", true); err != nil {
		return err
	}
	report, err := p.Status(io.Verbosity >= ui.Debug)
	if err != nil {
		return err
	}
	code := statusCode(report)
	if view != nil {
		drawStatus(c, view, report, c.Input.OptionBool("verbose"))
	} else {
		writeStatus(io, report, c.Input.OptionBool("verbose"))
	}
	if err := p.DispatchScript("post-status-cmd", true); err != nil {
		return err
	}
	if code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}

// writeStatus prints the report as doExecute does.
func writeStatus(io *ui.IO, report *project.StatusReport, verbose bool) {
	if report.Empty() {
		io.WriteError("<info>No local changes</info>")
		return
	}
	writeStatusSections(io, report, verbose)
}

// statusCode is the exit code for the kinds of change the report has.
func statusCode(report *project.StatusReport) int {
	code := 0
	if len(report.Changes) > 0 {
		code += statusChanged
	}
	if len(report.Unpushed) > 0 {
		code += statusUnpushed
	}
	if len(report.Versions) > 0 {
		code += statusVersions
	}
	return code
}

func writeStatusSections(io *ui.IO, report *project.StatusReport, verbose bool) {
	paths := func(heading string, entries []project.PathText) {
		if len(entries) == 0 {
			return
		}
		io.WriteError(heading)
		for _, entry := range entries {
			if verbose {
				io.Write("<info>" + entry.Path + "</info>:")
				io.Write(indentChanges(entry.Text))
			} else {
				io.Write(entry.Path)
			}
		}
	}
	paths(composerTagged("error", "You have changes in the following dependencies:"), report.Changes)
	paths(composerTagged("warning", "You have unpushed changes on the current branch in the following dependencies:"), report.Unpushed)
	if len(report.Versions) > 0 {
		io.WriteError(composerTagged("warning", "You have version variations in the following dependencies:"))
		for _, change := range report.Versions {
			if !verbose {
				io.Write(change.Path)
				continue
			}
			io.Write("<info>" + change.Path + "</info>:")
			io.Write(fmt.Sprintf("    From <comment>%s</comment> to <comment>%s</comment>", versionText(io, change.PreviousVersion, change.PreviousRef), versionText(io, change.CurrentVersion, change.CurrentRef)))
		}
	}
	if !verbose {
		io.WriteError("Use --verbose (-v) to see a list of files")
	}
}

// versionText is a version, or the ref when there is none, with the ref added at -vv.
func versionText(io *ui.IO, version, ref string) string {
	text := version
	if text == "" || text == "0" {
		text = ref
	}
	if io.Verbosity >= ui.VeryVerbose {
		text += " (" + ref + ")"
	}
	return text
}

// indentChanges indents each line of a change list by four spaces.
func indentChanges(changes string) string {
	lines := strings.Split(changes, "\n")
	for i, line := range lines {
		lines[i] = "    " + strings.TrimLeft(line, phpjson.TrimSet)
	}
	return strings.Join(lines, "\n")
}

// drawStatus is the report in Pico's design: a panel per kind of change with each package's path, its
// files when verbose, then a count and how to see the files.
func drawStatus(c *Context, view *reportView, report *project.StatusReport, verbose bool) {
	io := c.IO
	defer view.flush()
	if report.Empty() {
		view.card(ui.Card{Tone: ui.ToneSuccess, Title: "No local changes", Body: []string{"The installed packages match what Pico installed."}})
		return
	}
	section := func(title string, entries []project.PathText) {
		if len(entries) == 0 {
			return
		}
		var rows []reportRow
		for _, entry := range entries {
			lines := changeLines(entry.Text)
			row := reportRow{cells: []string{"<pico-name>" + ui.Escape(displayPath(c, entry.Path)) + "</pico-name>"}}
			if len(lines) > 0 {
				row.cells = append(row.cells, "<pico-muted>"+ui.Count(len(lines), "file")+"</pico-muted>")
			}
			if verbose {
				for _, line := range lines {
					row.notes = append(row.notes, "<pico-muted>"+ui.Escape(line)+"</pico-muted>")
				}
			}
			rows = append(rows, row)
		}
		view.section(title, rows)
	}
	section("Changed files", report.Changes)
	section("Unpushed commits", report.Unpushed)
	if len(report.Versions) > 0 {
		var rows []reportRow
		for _, change := range report.Versions {
			rows = append(rows, reportRow{cells: []string{"<pico-name>" + ui.Escape(displayPath(c, change.Path)) + "</pico-name>",
				ui.Escape(versionText(io, change.PreviousVersion, change.PreviousRef)) + " <pico-muted>" + arrow(io) + "</pico-muted> " + ui.Escape(versionText(io, change.CurrentVersion, change.CurrentRef))}})
		}
		view.section("Checked out at another version", rows)
	}
	if n := len(report.Changes); n > 0 {
		view.addSummary("<pico-danger>" + ui.Count(n, "package") + " changed</pico-danger>")
	}
	if n := len(report.Unpushed); n > 0 {
		view.addSummary("<pico-warning>" + ui.Count(n, "package") + " with unpushed commits</pico-warning>")
	}
	if n := len(report.Versions); n > 0 {
		view.addSummary("<pico-warning>" + ui.Count(n, "package") + " at another version</pico-warning>")
	}
	if !verbose {
		view.card(ui.Card{Tone: ui.ToneNote, Title: "See what changed", Try: []string{"<pico-name>pico status -v</pico-name>  <pico-muted>lists the changed files</pico-muted>"}})
	}
}

// changeLines are a change list's lines without their indent or blank lines.
func changeLines(text string) []string {
	var lines []string
	for line := range strings.SplitSeq(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}
