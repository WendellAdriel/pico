package cli

import (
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
	results, exitCode, err := p.CheckPlatformReqs(in.OptionBool("lock"), in.OptionBool("no-dev"))
	if err != nil {
		return err
	}
	if format, _ := in.Option("format").(string); format == "json" {
		rows := phpjson.NewArray()
		for _, result := range results {
			rows.Append(platformResultJSON(result))
		}
		encoded, err := jsonfile.Encode(rows, jsonfile.DefaultIndent)
		if err != nil {
			return err
		}
		io.Write(ui.Escape(encoded))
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
