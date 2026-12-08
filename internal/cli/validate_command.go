package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/authfile"
	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/configvalidator"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/manifest"
	"github.com/WendellAdriel/pico/internal/manifestname"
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
	defaultFile := file == ""
	if file == "" {
		var err error
		if file, err = composerconfig.ComposerFile(composerconfig.Env(c.Env.Getenv)); err != nil {
			return err
		}
	}
	if !fsutil.Exists(file) {
		notice := ui.Failure("<error>"+file+" not found.</error>",
			ui.Escape(file+" doesn't exist"), "Run validate in the project's folder, or pass the file's path.")
		if defaultFile {
			notice.Card.Title = "No " + ui.Escape(ui.ManifestName()) + " here"
			notice = notice.WithTry("<pico-name>pico init</pico-name> <pico-muted>starts a project</pico-muted>")
		}
		io.Notify(ui.Normal, notice)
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
	name := file
	if yamlPath := yamlManifestOf(c.Env, file); defaultFile && yamlPath != "" {
		name = yamlPath
		result.Warnings = append(result.Warnings, credentialWarnings(file)...)
		result = withYAMLLines(result, inDirectory(getwd(c.Env), yamlPath))
	}
	var view *reportView
	if drawsReports(io) {
		view = startReport(c, "validate", strings.TrimPrefix(name, "./"))
	}
	report := validationResult(io, view, name, result, checkPublish, checkLock, lockErrors, true, strict)
	exitCode, reports := report.code, []validationReport{report}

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
			report := validationResult(io, view, dep.Name, result, checkPublish, false, nil, false, strict)
			exitCode, reports = max(exitCode, report.code), append(reports, report)
		}
	}
	if view != nil {
		validationSummary(view, name, reports)
		view.flush()
	}
	eventCode, err := c.commandEventCode(p)
	if err != nil {
		return err
	}
	if exitCode = max(exitCode, eventCode); exitCode != 0 {
		return &ExitError{Code: exitCode}
	}
	return nil
}

// yamlManifestOf is the pico.yaml that file is generated from, or "" when composer.json is the manifest.
func yamlManifestOf(env *Env, file string) string {
	files := manifestname.Select(composerValue(env), func(path string) bool {
		_, err := env.Stat(path)
		return err == nil
	})
	if files.YAML == "" || filepath.Clean(files.JSON) != filepath.Clean(file) {
		return ""
	}
	if !strings.HasPrefix(files.YAML, ".") && !filepath.IsAbs(files.YAML) {
		return "./" + files.YAML
	}
	return files.YAML
}

// shownManifest is the manifest a message names: pico.yaml in a pico.yaml project, since Pico carries the
// composer.json change into it, else file.
func shownManifest(env *Env, file string) string {
	if yaml := yamlManifestOf(env, file); yaml != "" {
		return yaml
	}
	return file
}

// explainYAML names pico.yaml, and the line of each problem, in a schema error about the composer.json
// Pico generated from it.
func explainYAML(err error, tracked *manifest.Tracked) error {
	var invalid *jsonfile.ValidationError
	if tracked == nil || !errors.As(err, &invalid) || !strings.Contains(invalid.Message, filepath.Base(tracked.Files().JSON)+`"`) {
		return err
	}
	yamlPath := tracked.Files().YAML
	header, folded, _ := strings.Cut(invalid.Message, "\n")
	var problems []string
	for line := range strings.Lines(folded) {
		problems = append(problems, strings.TrimPrefix(strings.TrimRight(line, "\r\n"), " - "))
	}
	located := withYAMLLines(configvalidator.Result{Errors: problems, Warnings: invalid.Errors}, yamlPath)
	message := strings.Replace(header, filepath.Base(tracked.Files().JSON), filepath.Base(yamlPath), 1)
	if len(located.Errors) > 0 {
		message += "\n - " + strings.Join(located.Errors, "\n - ")
	}
	return &jsonfile.ValidationError{Message: message, Errors: located.Warnings}
}

// credentialWarnings warns about credentials in the config of a composer.json generated from pico.yaml,
// which is committed: they belong in pico.auth.yaml.
func credentialWarnings(file string) []string {
	data, err := os.ReadFile(file) // #nosec G304 -- the project's generated manifest.
	if err != nil {
		return nil
	}
	decoded, err := phpjson.Decode(data, true)
	if err != nil {
		return nil
	}
	settings, _ := phpjson.Path(decoded, "config").(*phpjson.Array)
	var warnings []string
	for _, key := range authfile.CredentialKeys {
		if settings == nil {
			break
		}
		if _, ok := settings.GetString(key); ok {
			warnings = append(warnings, "config."+key+" : holds credentials, which belong in "+authfile.FileName+". Run pico init --force to move them there.")
		}
	}
	return warnings
}

// withYAMLLines adds the pico.yaml line to each problem that names a composer.json property.
func withYAMLLines(r configvalidator.Result, yamlPath string) configvalidator.Result {
	data, err := os.ReadFile(yamlPath) // #nosec G304 -- the project's manifest.
	if err != nil {
		return r
	}
	mark := func(lines []string) []string {
		out := make([]string, len(lines))
		for i, line := range lines {
			out[i] = line
			if key, _, found := strings.Cut(line, " : "); found && !strings.Contains(key, " ") {
				if at := manifest.Locate(data, key); at > 0 {
					out[i] = line + " (" + filepath.Base(yamlPath) + " line " + strconv.Itoa(at) + ")"
				}
			}
		}
		return out
	}
	r.Errors, r.PublishErrors, r.Warnings = mark(r.Errors), mark(r.PublishErrors), mark(r.Warnings)
	return r
}

// validationResult prints ValidateCommand::outputResult, in Pico's design on a color terminal, and returns
// its exit code: 2 for checked errors, 1 for warnings with --strict, and 0 otherwise.
func validationResult(io *ui.IO, view *reportView, name string, r configvalidator.Result, checkPublish, checkLock bool, lockErrors []string, printSchemaURL, strict bool) validationReport {
	report := newValidationReport(r, checkPublish, checkLock, lockErrors, printSchemaURL, strict)
	if view != nil {
		report.draw(view, name)
	} else {
		report.print(io, name)
	}
	return report
}

// validationSummary ends the drawn report: the counts, and the next step when a file has problems.
func validationSummary(view *reportView, name string, reports []validationReport) {
	errors, warnings, schema := 0, 0, false
	for _, report := range reports {
		e, w := report.problems()
		errors, warnings = errors+e, warnings+w
		schema = schema || report.printURL
	}
	view.addSummary(ui.Count(len(reports), "file") + " checked")
	if errors > 0 {
		view.addSummary(badge("pico-danger", ui.Count(errors, "error")))
	}
	if warnings > 0 {
		view.addSummary(badge("pico-warning", ui.Count(warnings, "warning")))
	}
	if errors == 0 && warnings == 0 {
		view.addSummary(badge("pico-success", "no problems"))
	}
	if schema {
		view.card(ui.Card{Tone: ui.ToneNote, Title: "Next steps", Body: []string{
			"Fix the problems above in " + ui.Escape(strings.TrimPrefix(name, "./")) + ".",
			"Schema: <pico-name>https://getcomposer.org/doc/04-schema.md</pico-name>",
		}})
	}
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

// draw adds the result to view: a panel with the file's status, then a panel per group of problems.
func (report validationReport) draw(view *reportView, name string) {
	io := view.io
	okMark, failedMark := "<pico-success>"+checkMark(io)+"</pico-success>", "<pico-danger>"+failMark(io)+"</pico-danger>"
	var status []string
	switch report.status {
	case validationInvalid:
		status = append(status, failedMark+" Invalid")
	case validationNotPublishable:
		status = append(status, okMark+" Valid for use in this project", failedMark+" Cannot be published as a package")
	case validationWarnings:
		status = append(status, okMark+" Valid, with warnings")
	case validationLockIssues:
		status = append(status, okMark+" Valid, but "+ui.Escape(ui.LockName())+" has "+report.lockKind)
	default:
		status = append(status, okMark+" Valid")
	}
	view.textSection(strings.TrimPrefix(name, "./"), status)
	for _, side := range []struct {
		mark   string
		groups []reportGroup
	}{{failedMark, report.errors}, {"<pico-warning>!</pico-warning>", report.warnings}} {
		for _, group := range side.groups {
			var rows []reportRow
			for _, line := range group.lines {
				rows = append(rows, reportRow{cells: append([]string{side.mark}, problemCells(reworded(io, line))...), wrap: true})
			}
			// Composer's "General errors" and "General warnings" read as "Errors" and "Warnings" in a panel title.
			title := strings.TrimPrefix(group.title, "General ")
			view.section(strings.ToUpper(title[:1])+title[1:], rows)
		}
	}
}

// problems counts the report's error and warning lines.
func (report validationReport) problems() (errors, warnings int) {
	for _, group := range report.errors {
		errors += len(group.lines)
	}
	for _, group := range report.warnings {
		warnings += len(group.lines)
	}
	return errors, warnings
}

// reworded applies Pico's wording, which stderr lines get on their way out, to a line printed raw.
func reworded(io *ui.IO, line string) string {
	if io.Wording == nil {
		return line
	}
	return io.Wording(line)
}

// problemCells splits a validator message into its property, in the name color, and the message, when it
// starts with a property.
func problemCells(line string) []string {
	if key, message, found := strings.Cut(line, " : "); found && !strings.Contains(key, " ") {
		return []string{"<pico-name>" + ui.Escape(key) + "</pico-name>", ui.Escape(message)}
	}
	return []string{"", ui.Escape(line)}
}
