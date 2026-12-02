package cli

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/ui"
)

// runCheckPlatformReqs is CheckPlatformReqsCommand::execute.
func runCheckPlatformReqs(c *Context) error {
	in, io := c.Input, c.IO
	io.Wording = PicoWording
	facts := project.StartPlatformProbe(c.Ctx, environOf(c.Env), c.Env.Getenv)
	p, err := c.loadProject("check-platform-reqs", false, facts)
	if err != nil {
		return err
	}
	format, _ := in.Option("format").(string)
	drawn := drawsReports(io) && format != "json"
	results, exitCode, err := p.CheckPlatformReqs(in.OptionBool("lock"), in.OptionBool("no-dev"), drawn)
	if err != nil {
		return err
	}
	if format == "json" {
		rows := phpjson.NewArray()
		for _, result := range results {
			rows.Append(platformResultJSON(result))
		}
		encoded, err := jsonfile.Encode(rows, jsonfile.DefaultIndent)
		if err != nil {
			return err
		}
		io.Write(ui.Escape(encoded))
	} else if drawn {
		drawPlatformResults(c, results, platformSource(c, p, in.OptionBool("lock")))
	} else {
		var rows [][]string
		for _, result := range results {
			rows = append(rows, platformResultRow(result))
		}
		for _, line := range ui.CompactTable(rows) {
			io.Write(line)
		}
	}
	if exitCode != 0 {
		return &ExitError{Code: exitCode}
	}
	return nil
}

var platformStatusTags = map[string]string{"success": "info", "failed": "error", "missing": "error"}

// platformResultRow is a text row: the name, the version, the failed link as Link::__toString writes it
// and again with its constraint as written, and the status.
func platformResultRow(r project.PlatformResult) []string {
	link, pretty := "", ""
	if r.Link != nil {
		described := ui.Escape(r.Link.Source + " " + r.Link.Description + " " + r.Link.Target)
		link = described + " (" + ui.Escape(r.Link.Constraint.String()) + ")"
		pretty = described + " (" + ui.Escape(r.Link.PrettyConstraint) + ")"
	}
	tag := platformStatusTags[r.Status]
	status := "<" + tag + ">" + r.Status + "</" + tag + ">"
	if r.Provider != "" {
		status += " <comment>provided by " + ui.Escape(r.Provider) + "</comment>"
	}
	return []string{ui.Escape(r.Name), ui.Escape(r.Version), link, pretty, strings.TrimRight(status, " ")}
}

// platformSource names what check-platform-reqs read: the lock file with --lock or with nothing installed,
// as CheckPlatformReqs decides, and the vendor folder otherwise.
func platformSource(c *Context, p *project.Project, lockOnly bool) string {
	if installed, err := p.Local.Packages(); lockOnly || err != nil || len(installed) == 0 {
		return ui.LockName()
	}
	return vendorPath(c, p, "")
}

// vendorPath is a path in the project's vendor folder as the header shows it: relative, with slashes.
func vendorPath(c *Context, p *project.Project, name string) string {
	path := filepath.ToSlash(displayPath(c, filepath.Join(p.VendorDir, name)))
	if name == "" {
		return path + "/"
	}
	return path
}

// drawPlatformResults draws the requirements in Pico's design: a panel with one row per package with its
// status, found version and, when it fails, the requirement it breaks, then the counts and the next step.
func drawPlatformResults(c *Context, results []project.PlatformResult, source string) {
	view := startReport(c, "check-platform-reqs", source)
	ok, fail := checkMark(c.IO), failMark(c.IO)
	var rows []reportRow
	var failed []string
	for _, r := range results {
		mark, version, note := badge("pico-success", ok), ui.Escape(r.Version), ""
		if r.Status != "success" {
			failed = append(failed, r.Name)
			mark = badge("pico-danger", fail)
		}
		if r.Status == "missing" {
			version = badge("pico-danger", "missing")
		}
		if r.Link != nil {
			// The root package is the project itself, which Composer names __root__.
			source := strings.ReplaceAll(r.Link.Source, "__root__", ui.ManifestName())
			note = "needs " + r.Link.PrettyConstraint + " · " + source
		}
		if r.Provider != "" {
			note = strings.TrimSpace(note + " · provided by " + r.Provider)
		}
		rows = append(rows, reportRow{cells: []string{mark, "<pico-name>" + ui.Escape(r.Name) + "</pico-name>", version, "<pico-muted>" + ui.Escape(note) + "</pico-muted>"}})
	}
	if len(rows) == 0 {
		view.card(ui.Card{Tone: ui.ToneSuccess, Title: "No platform requirements to check",
			Body: []string{"No package needs a PHP version or extension."}})
		view.flush()
		return
	}
	view.section("Platform", rows)
	view.addSummary(badge("pico-success", strconv.Itoa(len(results)-len(failed))+" met"))
	if len(failed) > 0 {
		view.addSummary(badge("pico-danger", strconv.Itoa(len(failed))+" not met"))
		try := []string{"pico install --ignore-platform-req=" + ui.Escape(failed[0])}
		view.card(ui.Card{Tone: ui.ToneError, Title: ui.Escape(count(len(failed), "requirement")) + " not met",
			Body: []string{"Install or enable " + ui.Escape(strings.Join(failed, ", ")) + " for the PHP that runs this project, or skip the check for one install."}, Try: try})
	}
	view.flush()
}

func platformResultJSON(r project.PlatformResult) *phpjson.Array {
	row := phpjson.NewArray()
	row.SetString("name", r.Name)
	row.SetString("version", r.Version)
	row.SetString("status", r.Status)
	if r.Link != nil {
		link := phpjson.NewArray()
		link.SetString("source", r.Link.Source)
		link.SetString("type", r.Link.Description)
		link.SetString("target", r.Link.Target)
		link.SetString("constraint", r.Link.PrettyConstraint)
		row.SetString("failed_requirement", link)
	} else {
		row.SetString("failed_requirement", nil)
	}
	if r.Provider != "" {
		row.SetString("provider", "provided by "+r.Provider)
	} else {
		row.SetString("provider", nil)
	}
	return row
}
