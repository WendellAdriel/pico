package cli

import (
	"errors"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/configvalidator"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// validateFileMissing is validate's exit code for a composer.json it cannot read.
const validateFileMissing = 3

// runValidate is ValidateCommand::execute.
func runValidate(c *Context) error {
	in, io := c.Input, c.IO
	io.Wording = PicoWording
	// BaseCommand::initialize loads the default project before every command and ignores every error but
	// invalid JSON. validate loads its file again, so warnings from loading show twice, as in Composer.
	if _, err := c.loadProject("validate", false, nil); errors.As(err, new(*jsonfile.ParsingError)) {
		return err
	}
	file, _ := in.Argument("file").(string)
	if file == "" {
		var err error
		if file, err = composerconfig.ComposerFile(composerconfig.Env(c.Env.Getenv)); err != nil {
			return err
		}
	}
	if !fsutil.Exists(file) {
		io.Notify(ui.Normal, ui.Failure("<error>"+file+" not found.</error>",
			ui.Escape(file+" doesn't exist"), "Run validate in the project's folder, or pass the file's path."))
		return &ExitError{Code: validateFileMissing}
	}
	if !fsutil.IsReadable(file) {
		io.Notify(ui.Normal, ui.Failure("<error>"+file+" is not readable.</error>",
			"Can't read "+ui.Escape(file), "Check the file's permissions."))
		return &ExitError{Code: validateFileMissing}
	}

	flags := packages.CheckAll
	if in.OptionBool("no-check-all") {
		flags = 0
	}
	checkPublish := !in.OptionBool("no-check-publish")
	checkVersion := !in.OptionBool("no-check-version")
	strict := in.OptionBool("strict")
	result, err := configvalidator.Validate(file, flags, checkVersion)
	if err != nil {
		return err
	}

	p, err := c.loadProjectFile("validate", file, false, nil)
	if err != nil {
		return err
	}
	checkLock := !in.OptionBool("no-check-lock") && phpjson.Truthy(configValue(p, "lock")) || in.OptionBool("check-lock")
	lockErrors, err := p.LockErrors()
	if err != nil {
		return err
	}
	exitCode := validationResult(io, file, result, checkPublish, checkLock, lockErrors, true, strict)

	if in.OptionBool("with-dependencies") {
		deps, err := p.DependencyManifests()
		if err != nil {
			return err
		}
		for _, dep := range deps {
			result, err := configvalidator.Validate(dep.File, flags, checkVersion)
			if err != nil {
				return err
			}
			exitCode = max(exitCode, validationResult(io, dep.Name, result, checkPublish, false, nil, false, strict))
		}
	}
	if exitCode != 0 {
		return &ExitError{Code: exitCode}
	}
	return nil
}

// validationResult prints ValidateCommand::outputResult, in Pico's design on a color terminal, and returns
// its exit code: 2 for checked errors, 1 for warnings with --strict, and 0 otherwise.
func validationResult(io *ui.IO, name string, r configvalidator.Result, checkPublish, checkLock bool, lockErrors []string, printSchemaURL, strict bool) int {
	report := newValidationReport(r, checkPublish, checkLock, lockErrors, printSchemaURL, strict)
	if drawsReports(io) {
		report.draw(io, name)
	} else {
		report.print(io, name)
	}
	return report.code
}

// validationStatus is which of outputResult's headlines applies.
type validationStatus int

const (
	validationValid validationStatus = iota
	validationInvalid
	validationNotPublishable
	validationWarnings
	validationLockIssues
)

type reportGroup struct {
	title string
	lines []string
	// prefixed groups print "- " before each line in Composer's output; lock problems print as they are.
	prefixed bool
}

type validationReport struct {
	status   validationStatus
	lockKind string
	printURL bool
	errors   []reportGroup
	warnings []reportGroup
	code     int
}

func newValidationReport(r configvalidator.Result, checkPublish, checkLock bool, lockErrors []string, printSchemaURL, strict bool) validationReport {
	var report validationReport
	switch {
	case len(r.Errors) > 0:
		report.status = validationInvalid
	case len(r.PublishErrors) > 0 && checkPublish:
		report.status, report.printURL = validationNotPublishable, printSchemaURL
	case len(r.Warnings) > 0:
		report.status, report.printURL = validationWarnings, printSchemaURL
	case len(lockErrors) > 0:
		report.status, report.lockKind = validationLockIssues, "warnings"
		if checkLock {
			report.lockKind = "errors"
		}
	}
	if len(r.Errors) > 0 {
		report.errors = append(report.errors, reportGroup{"General errors", r.Errors, true})
	}
	if len(r.Warnings) > 0 {
		report.warnings = append(report.warnings, reportGroup{"General warnings", r.Warnings, true})
	}
	if len(r.PublishErrors) > 0 && checkPublish {
		report.errors = append(report.errors, reportGroup{"Publish errors", r.PublishErrors, true})
	}
	// Unchecked lock problems are shown as warnings but do not count for --strict.
	if len(lockErrors) > 0 {
		if checkLock {
			report.errors = append(report.errors, reportGroup{"Lock file errors", lockErrors, false})
		} else {
			report.warnings = append(report.warnings, reportGroup{"Lock file warnings", lockErrors, false})
		}
	}
	switch {
	case len(report.errors) > 0:
		report.code = 2
	case strict && len(r.Warnings) > 0:
		report.code = 1
	}
	return report
}

// print writes Composer's lines.
func (report validationReport) print(io *ui.IO, name string) {
	switch report.status {
	case validationInvalid:
		io.Notify(ui.Normal, ui.Failure("<error>"+name+" is invalid, the following errors/warnings were found:</error>",
			ui.Escape(name+" is invalid"), "The problems are listed below."))
	case validationNotPublishable:
		io.WriteError("<info>" + name + " is valid for simple usage with Composer but has</info>")
		io.WriteError("<info>strict errors that make it unable to be published as a package</info>")
	case validationWarnings:
		io.WriteError("<info>" + name + " is valid, but with a few warnings</info>")
	case validationLockIssues:
		io.Write("<info>" + name + " is valid but your composer.lock has some " + report.lockKind + "</info>")
	default:
		io.Write("<info>" + name + " is valid</info>")
	}
	if report.printURL {
		io.Notify(ui.Normal, ui.Note("<warning>See https://getcomposer.org/doc/04-schema.md for details on the schema</warning>",
			"Schema reference", "https://getcomposer.org/doc/04-schema.md"))
	}
	for _, side := range []struct {
		style  string
		groups []reportGroup
	}{{"error", report.errors}, {"warning", report.warnings}} {
		for _, group := range side.groups {
			io.WriteError("<" + side.style + "># " + group.title + "</" + side.style + ">")
			for _, line := range group.lines {
				if group.prefixed {
					line = "- " + line
				}
				io.WriteError(line)
			}
		}
	}
}

// draw prints the result on stdout as a panel: the file's status, then its problems by group.
func (report validationReport) draw(io *ui.IO, name string) {
	ok, fail, warn := "✓", "✗", "!"
	if io.ASCII {
		ok, fail = "ok", "x"
	}
	var lines []string
	switch report.status {
	case validationInvalid:
		lines = append(lines, "<pico-danger>"+fail+"</pico-danger> Invalid")
	case validationNotPublishable:
		lines = append(lines, "<pico-success>"+ok+"</pico-success> Valid for use in this project",
			"<pico-danger>"+fail+"</pico-danger> Cannot be published as a package")
	case validationWarnings:
		lines = append(lines, "<pico-success>"+ok+"</pico-success> Valid, with warnings")
	case validationLockIssues:
		lines = append(lines, "<pico-success>"+ok+"</pico-success> Valid, but composer.lock has "+report.lockKind)
	default:
		lines = append(lines, "<pico-success>"+ok+"</pico-success> Valid")
	}
	width := io.Width
	if width <= 0 {
		width = 80
	}
	// Text inside the panel: its margin, borders and padding take 8 columns.
	inner := width - 8
	var rendered []string
	for _, line := range lines {
		rendered = append(rendered, ui.Format(line, true))
	}
	for _, side := range []struct {
		symbol string
		groups []reportGroup
	}{{"<pico-danger>" + fail + "</pico-danger>", report.errors}, {"<pico-warning>" + warn + "</pico-warning>", report.warnings}} {
		for _, group := range side.groups {
			rendered = append(rendered, "", ui.Format("<pico-heading>"+group.title+"</pico-heading>", true))
			for _, line := range group.lines {
				// Wrapped rows continue under the text, not under the symbol.
				wrapped := ansi.Wrap(ui.Format(problemLine(reworded(io, line)), true), inner-2, "")
				for i, part := range strings.Split(wrapped, "\n") {
					prefix := "  "
					if i == 0 {
						prefix = ui.Format(side.symbol, true) + " "
					}
					rendered = append(rendered, prefix+part)
				}
			}
		}
	}
	if report.printURL {
		rendered = append(rendered, "", ui.Format("<pico-muted>Schema: https://getcomposer.org/doc/04-schema.md</pico-muted>", true))
	}
	panelWidth := 0
	for _, line := range rendered {
		panelWidth = max(panelWidth, ansi.StringWidth(line)+4)
	}
	io.WriteRaw("\n" + ui.Panel(strings.TrimPrefix(name, "./"), rendered, min(panelWidth, width-len(ui.Indent)), io.ASCII, true) + "\n")
}

// reworded applies Pico's wording, which stderr lines get on their way out, to a line printed raw.
func reworded(io *ui.IO, line string) string {
	if io.Wording == nil {
		return line
	}
	return io.Wording(line)
}

// problemLine shows a validator message's property in the name color, when it starts with one.
func problemLine(line string) string {
	if key, message, found := strings.Cut(line, " : "); found && !strings.Contains(key, " ") {
		return "<pico-name>" + ui.Escape(key) + "</pico-name>  " + ui.Escape(message)
	}
	return ui.Escape(line)
}
