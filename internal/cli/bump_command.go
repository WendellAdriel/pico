package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/ui"
)

// runBump is BumpCommand::execute: it raises the lower bound of each requirement to the locked version.
func runBump(c *Context) error {
	in := c.Input
	c.IO.Wording = PicoWording
	return bump(c, nil, bumpRun{
		devOnly:   in.OptionBool("dev-only"),
		noDevOnly: in.OptionBool("no-dev-only"),
		dryRun:    in.OptionBool("dry-run"),
		filter:    inputList(in.Argument("packages")),
		devHint:   "--dev-only",
	})
}

// bumpRun is doBump's arguments. devHint is the flag the library warning suggests.
type bumpRun struct {
	devOnly, noDevOnly, dryRun bool
	filter                     []string
	devHint                    string
}

// bump is BumpCommand::doBump on the project p, or the project it loads when p is nil.
func bump(c *Context, p *project.Project, run bumpRun) error {
	file, err := composerconfig.ComposerFile(composerconfig.Env(c.Env.Getenv))
	if err != nil {
		return err
	}
	if err := checkBumpable(file); err != nil {
		ui.Report(c.IO, ui.Normal, ui.Failure("<error>"+err.Error()+"</error>", ui.Escape(err.Error()), "Pico writes the new constraints into it."))
		return &ExitError{Code: 1}
	}
	if p == nil {
		if p, err = c.loadProject("bump", false, nil); err != nil {
			return err
		}
		if err := c.commandEvent(p); err != nil {
			return err
		}
	}
	shown := strings.TrimPrefix(shownManifest(c.Env, file), "./")
	drawn := drawsReports(c.IO)
	var view *reportView
	if drawn {
		detail := shown
		if run.dryRun {
			detail += " · dry run"
		}
		view = startReport(c, "bump", detail)
	}
	updates, fromLock, err := p.BumpUpdates(run.devOnly, run.noDevOnly, run.filter)
	if errors.Is(err, project.ErrLockOutdated) {
		ui.Report(c.IO, ui.Normal, ui.Failure("<error>"+err.Error()+"</error>", "The lock is out of date",
			"Run the update that brings it in line with "+ui.Escape(shown)+" before bumping.").WithTry("pico update --lock"))
		return &ExitError{Code: 2}
	}
	if err != nil {
		return err
	}
	if p.Root.Data().PackageType() != "project" && !run.devOnly {
		warnLibraryBump(c, p, file, run.devHint)
	}
	refreshed := false
	if !run.dryRun {
		if refreshed, err = p.WriteBump(updates); err != nil {
			return err
		}
	}
	if drawn {
		drawBump(c, view, updates, bumpOutcome{dryRun: run.dryRun, fromLock: fromLock, refreshed: refreshed}, shown)
	} else {
		writeBumpLines(c, updates, run.dryRun, file)
	}
	if run.dryRun && len(updates) > 0 {
		return &ExitError{Code: 1}
	}
	return nil
}

// checkBumpable is bump's check that composer.json can be read and written, by writing it back as it is,
// since is_writable is not reliable on network mounts.
func checkBumpable(file string) error {
	if !fsutil.IsReadable(file) {
		return fmt.Errorf("%s is not readable.", file)
	}
	contents, err := os.ReadFile(file) // #nosec G304 -- the project's composer.json.
	if err != nil {
		return fmt.Errorf("%s is not readable.", file)
	}
	if !fsutil.IsWritable(file) && os.WriteFile(file, contents, 0o666) != nil { // #nosec G306 G703 -- the manifest the command resolved; it exists and its mode is kept.
		return fmt.Errorf("%s is not writable.", file)
	}
	return nil
}

// warnLibraryBump is the warning that bumping a library narrows what its users can install.
func warnLibraryBump(c *Context, p *project.Project, file, devHint string) {
	composer := "<warning>Warning: Bumping dependency constraints is not recommended for libraries as it will narrow down your dependencies and may cause problems for your users.</warning>"
	try := []string{"pico bump " + devHint}
	if strings.HasPrefix(devHint, "--bump-after-update") {
		try = []string{"pico update " + devHint}
	}
	if data, err := jsonfile.New(file).Read(); err == nil && phpjson.Path(data, "type") == nil {
		composer += "\n<warning>If your package is not a library, you can explicitly specify the \"type\" by using \"composer config type project\".</warning>" +
			"\n<warning>Alternatively you can use " + devHint + " to only bump dependencies within \"require-dev\".</warning>"
		try = append(try, "pico config type project")
	}
	name := p.Root.PrettyName()
	if name == "" || name == "__root__" {
		name = filepath.Base(filepath.Dir(file))
	}
	ui.Report(c.IO, ui.Normal, ui.Warning(composer, ui.Escape(name)+" is a library",
		"Raising the lower bounds of a library's requirements narrows what its users can install with it.").WithTry(try...))
}

// writeBumpLines prints Composer's lines for the bump.
func writeBumpLines(c *Context, updates []project.BumpUpdate, dryRun bool, file string) {
	switch {
	case len(updates) == 0:
		c.IO.Write("<info>No requirements to update in " + file + ".</info>")
	case dryRun:
		c.IO.Write("<info>" + file + " would be updated with:</info>")
		for _, update := range updates {
			c.IO.Write(fmt.Sprintf("<info> - %s.%s: %s</info>", update.Type, update.Name, update.To))
		}
	default:
		c.IO.Write(fmt.Sprintf("<info>%s has been updated (%d changes).</info>", file, len(updates)))
	}
}

// bumpOutcome is what a bump read and wrote, for its summary.
type bumpOutcome struct {
	dryRun, fromLock, refreshed bool
}

// drawBump draws the changed constraints and a summary of what was written.
func drawBump(c *Context, view *reportView, updates []project.BumpUpdate, outcome bumpOutcome, shown string) {
	if len(updates) == 0 {
		source := "locked"
		if !outcome.fromLock {
			source = "installed"
		}
		view.addSummary(checkMark(c.IO)+" Nothing to bump", "<pico-muted>every requirement already starts at the "+source+" version</pico-muted>")
		view.flush()
		return
	}
	var rows []reportRow
	for _, update := range updates {
		rows = append(rows, reportRow{cells: []string{update.Type, "<pico-name>" + ui.Escape(update.Name) + "</pico-name>", ui.Escape(update.From), "→",
			"<pico-accent>" + ui.Escape(update.To) + "</pico-accent>"}})
	}
	view.section("Constraints", rows)
	changed := ui.Count(len(updates), "constraint")
	if outcome.dryRun {
		view.addSummary(changed+" would change", "<pico-muted>nothing written</pico-muted>", "<pico-muted>exit 1</pico-muted>")
		view.card(ui.Card{Tone: ui.ToneNote, Title: "Write the change", Try: []string{"pico bump"}})
		view.flush()
		return
	}
	written := "composer.json updated"
	if shown != "composer.json" && strings.HasSuffix(shown, ".yaml") {
		written = shown + " and composer.json updated"
	}
	view.addSummary("<pico-success>"+checkMark(c.IO)+" "+changed+" bumped</pico-success>", "<pico-muted>"+written+"</pico-muted>")
	if outcome.refreshed {
		view.addSummary("<pico-muted>pico.lock hash refreshed</pico-muted>")
	}
	view.flush()
}
