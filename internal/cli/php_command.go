package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/phpinstall"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/script"
	"github.com/WendellAdriel/pico/internal/ui"
)

// phpActions are the actions of pico php, in the order help lists them.
var phpActions = []string{"list", "install", "uninstall", "use", "pin", "info", "ini"}

var phpCommand = Command{Name: "php", Description: "Installs and manages the PHP versions Pico runs",
	Help: "The <info>php</info> command installs StaticPHP's prebuilt PHP binaries and manages their settings:\n\n" +
		"  <info>%command.full_name% list [--installed|--uninstalled]</info>  shows the builds for this machine\n" +
		"  <info>%command.full_name% install 8.4 [--set bulk]</info>          installs the newest 8.4 build\n" +
		"  <info>%command.full_name% uninstall 8.4 [--set bulk]</info>        removes it\n" +
		"  <info>%command.full_name% use 8.4|system [--set bulk]</info>       chooses the PHP for every project\n" +
		"  <info>%command.full_name% pin 8.4 [--set bulk] [--unset]</info>    chooses the PHP for this project\n" +
		"  <info>%command.full_name% info [8.4] [--set bulk]</info>           shows a build and its extensions\n" +
		"  <info>%command.full_name% ini [key [value]]</info>                 shows or changes the shared php.ini\n\n" +
		"Sets: <info>common</info> (the default), <info>bulk</info> (more extensions) and <info>minimal</info>.",
	Definition: Definition{
		Arguments: []Argument{
			{Name: "action", Required: true, Description: "list, install, uninstall, use, pin, info or ini"},
			{Name: "args", Array: true, Description: "The PHP version line, such as 8.4, or the ini key and value", Default: []string{}},
		},
		Options: []Option{
			{Name: "set", AcceptValue: true, ValueRequired: true, Description: "The extension set: common, bulk or minimal"},
			{Name: "installed", Description: "list: only installed builds", Default: false},
			{Name: "uninstalled", Description: "list: only builds that are not installed", Default: false},
			{Name: "unset", Description: "ini, pin: remove the setting or the pin", Default: false},
			{Name: "edit", Description: "ini: open php.ini in your editor", Default: false},
			{Name: "all", Description: "ini: list every setting PHP uses", Default: false},
			{Name: "no-progress", Description: "Do not output download progress.", Default: false},
		},
	},
	Run: runPHP}

// phpRun is one pico php run.
type phpRun struct {
	c       *Context
	m       *phpinstall.Manager
	view    *reportView
	started time.Time
	spaced  bool
}

func runPHP(c *Context) error {
	c.IO.Wording = PicoWording
	action := strings.ToLower(c.Input.Argument("action").(string))
	if !slices.Contains(phpActions, action) {
		return consoleErrorf("Unknown php action %q. Use one of: %s.", action, strings.Join(phpActions, ", ")).
			titled("Unknown php action "+ui.Escape(action), "Use one of: <pico-name>"+strings.Join(phpActions, "</pico-name>, <pico-name>")+"</pico-name>.")
	}
	if set := c.Input.OptionString("set"); set != "" && !slices.Contains(phpinstall.Sets, set) {
		return consoleErrorf("Unknown set %q. Use one of: %s.", set, strings.Join(phpinstall.Sets, ", ")).
			titled("Unknown set "+ui.Escape(set), "Use one of: <pico-name>"+strings.Join(phpinstall.Sets, "</pico-name>, <pico-name>")+"</pico-name>.")
	}
	m, err := c.App.phpManager(c.IO, c.Env)
	if err != nil {
		return err
	}
	r := &phpRun{c: c, m: m, started: time.Now()}
	args, _ := c.Input.Argument("args").([]string)
	switch action {
	case "list":
		return r.list()
	case "install":
		return r.install(args)
	case "uninstall":
		return r.uninstall(args)
	case "use":
		return r.use(args)
	case "pin":
		return r.pin(args)
	case "info":
		return r.info(args)
	}
	return r.ini(args)
}

// phpManager places builds under Pico's data folder and their archives under the cache folder.
func (a *App) phpManager(out *ui.IO, env *Env) (*phpinstall.Manager, error) {
	m, err := phpinstall.Local(env.Getenv)
	if err != nil {
		return nil, err
	}
	config, err := a.factory(out, env).CreateConfig(getwd(env))
	if err != nil {
		return nil, err
	}
	cacheDir, err := config.Get("cache-dir", 0)
	if err != nil {
		return nil, err
	}
	http, err := project.NewHTTP(config, out, env.Getenv, "php")
	if err != nil {
		return nil, err
	}
	m.HTTP, m.Index, m.Cache = http, phpinstall.Index, filepath.Join(phpjson.ToString(cacheDir), "php")
	// Tests serve a recorded index.
	if testing, _ := env.Getenv("COMPOSER_TESTS_ARE_RUNNING"); testing != "" {
		if index, ok := env.Getenv("PICO_PHP_INDEX"); ok && index != "" {
			m.Index = index
		}
	}
	return m, nil
}

// linkShim creates the php shim when it is missing. A failure only means php in a shell keeps finding
// the system PHP, so it does not stop the command.
func (r *phpRun) linkShim() {
	if r.c.Env.Executable != "" {
		_ = phpinstall.LinkShim(phpinstall.ShimDir(r.c.Env.Getenv), r.c.Env.Executable)
	}
}

// header starts Pico's view on a color terminal; plain output has none.
func (r *phpRun) header(detail string) {
	if r.view == nil && drawsReports(r.c.IO) {
		r.view = startReport(r.c, "php", detail)
	}
}

// step prints a done step under the header, or the plain line without one.
func (r *phpRun) step(text, plain string) {
	if r.view == nil {
		if plain != "" {
			r.c.IO.WriteError(ui.Escape(plain))
		}
		return
	}
	if !r.spaced {
		r.spaced = true
		r.c.IO.Write("")
	}
	r.c.IO.Write("  <pico-success>" + checkMark(r.c.IO) + "</pico-success> " + ui.Escape(text))
}

// fail reports a notice and ends the run with exit code 1.
func (r *phpRun) fail(n ui.Notice) error {
	if r.view != nil {
		r.view.card(n.Card)
		r.view.flush()
	} else {
		ui.Report(r.c.IO, ui.Quiet, n)
	}
	return &ExitError{Code: 1}
}

func (r *phpRun) path(path string) string { return tildePath(r.c.Env, path) }

// lineArg reads the version line argument, such as 8.4. A patch such as 8.4.28 names its line.
func (r *phpRun) lineArg(args []string, action string) (string, error) {
	if len(args) != 1 {
		return "", consoleErrorf("pico php %s needs one PHP version line, such as 8.4.", action).
			titled("Name a PHP version", "Such as <pico-name>pico php "+action+" 8.4</pico-name>.")
	}
	return phpinstall.LineOf(args[0]), nil
}

// set is --set, or the default set.
func (r *phpRun) set() string {
	if set := r.c.Input.OptionString("set"); set != "" {
		return set
	}
	return phpinstall.Sets[0]
}

// latestError explains a line the index lacks or a set with no build for this machine.
func (r *phpRun) latestError(err error, line, set string) error {
	var unknown *phpinstall.UnknownLineError
	var notBuilt *phpinstall.NotBuiltError
	switch {
	case errors.As(err, &unknown):
		if len(unknown.Lines) == 0 {
			return err
		}
		lines := strings.Join(unknown.Lines, ", ")
		return r.fail(ui.Failure("<error>No PHP "+ui.Escape(line)+" build. StaticPHP builds "+ui.Escape(lines)+".</error>",
			"No PHP "+ui.Escape(line)+" build", ui.Escape("StaticPHP builds "+lines+". Name a version line, such as "+unknown.Lines[len(unknown.Lines)-1]+".")).
			WithTry("pico php list"))
	case errors.As(err, &notBuilt):
		body := "StaticPHP has no " + set + " build for " + notBuilt.Platform + "."
		try := []string{"pico php list <pico-muted>for the builds this machine has</pico-muted>"}
		if notBuilt.Platform == "macos-x86_64" {
			body = "StaticPHP builds only the minimal set for Intel Macs, which has no curl, openssl or PDO. Pico uses the php on your PATH on this Mac."
			try = []string{"pico php install " + line + " --set minimal", "brew install php <pico-muted>for a full PHP</pico-muted>"}
		}
		return r.fail(ui.Failure("<error>"+ui.Escape(err.Error())+".</error>",
			"No "+ui.Escape(set)+" build of PHP "+ui.Escape(line)+" for this machine", ui.Escape(body)).WithTry(try...))
	}
	return err
}

func (r *phpRun) install(args []string) error {
	line, err := r.lineArg(args, "install")
	if err != nil {
		return err
	}
	set := r.set()
	r.header("install  " + line + " " + set)
	ctx := r.c.Ctx
	b, err := r.m.Latest(ctx, set, line)
	if err != nil {
		return r.latestError(err, line, set)
	}
	if err := r.m.EnsureIni(); err != nil {
		return err
	}
	r.linkShim()
	result, err := r.downloadBuild(ctx, b)
	var mismatch *phpinstall.ChecksumError
	if errors.As(err, &mismatch) {
		return r.fail(ui.Failure("<error>"+ui.Escape("The download does not match its checksum: expected sha256 "+mismatch.Want+", got "+mismatch.Got+". Nothing was installed.")+"</error>",
			"The download does not match its checksum",
			ui.Escape(b.File)+" should have sha256 <pico-name>"+short(mismatch.Want)+"</pico-name> but has <pico-name>"+short(mismatch.Got)+"</pico-name>. Pico deleted it and installed nothing.").
			WithTry("pico php install " + line + setFlag(set) + " <pico-muted>to download it again</pico-muted>"))
	}
	if err != nil {
		return err
	}
	if result.Current {
		if r.view == nil {
			r.c.IO.WriteError(ui.Escape("PHP " + b.Version + " (" + set + ") is the newest " + line + " build, already in " + result.Dir))
			return nil
		}
		r.view.addSummary(badge("pico-success", checkMark(r.c.IO)+" PHP "+b.Version+" is the newest "+line+" build"))
		r.view.card(ui.Card{Tone: ui.ToneNote, Title: "Nothing was downloaded", Body: []string{ui.Escape("It is already in " + r.path(result.Dir) + ".")}})
		r.view.flush()
		return nil
	}
	if result.Cached {
		r.step("Reused "+b.File+" from the cache", "")
	} else {
		r.step("Downloaded "+b.File+" ("+diskSize(b.Size)+")", "")
	}
	r.step("Checksum matches the StaticPHP index", "Checksum matches the StaticPHP index")
	r.step("Unpacked to "+r.path(result.Dir), "")
	for _, old := range result.Removed {
		r.step("Removed "+old, "Removed PHP "+old+" ("+set+")")
	}
	if r.view == nil {
		r.c.IO.WriteError(ui.Escape("Installed PHP " + b.Version + " (" + set + ") in " + result.Dir))
		return nil
	}
	summary := "Installed PHP " + b.Version
	if len(result.Removed) > 0 {
		summary = "PHP " + result.Removed[len(result.Removed)-1] + " → " + b.Version
	}
	r.view.addSummary(badge("pico-success", checkMark(r.c.IO)+" "+summary), badge("pico-muted", ui.FormatElapsed(time.Since(r.started))))
	if len(result.Removed) == 0 {
		r.view.card(ui.Card{Tone: ui.ToneSuccess, Title: ui.Escape("PHP " + b.Version + " · " + set),
			Body: []string{ui.Escape("Pico keeps it in " + r.path(result.Dir) + ". Nothing uses it until you choose it.")},
			Try:  []string{"pico php use " + line + setFlag(set) + " <pico-muted>for every project</pico-muted>", "pico php pin " + line + setFlag(set) + " <pico-muted>for this project</pico-muted>"}})
	}
	r.view.flush()
	return nil
}

// downloadBuild installs b with a progress bar on a terminal.
func (r *phpRun) downloadBuild(ctx context.Context, b phpinstall.Build) (phpinstall.Result, error) {
	var bar *ui.Progress
	stop := make(chan struct{})
	watched := make(chan struct{})
	started := false
	progress := func(partial string) {
		started = true
		if r.view == nil {
			r.c.IO.WriteError(ui.Escape("Downloading " + b.File + " (" + diskSize(b.Size) + ")"))
		}
		if r.view == nil || noProgress(r.c) {
			close(watched)
			return
		}
		bar = r.c.IO.StartProgress(ctx, "  Downloading "+b.File, b.Size)
		go func() {
			defer close(watched)
			var seen int64
			ticker := time.NewTicker(100 * time.Millisecond)
			defer ticker.Stop()
			for {
				if info, err := os.Stat(partial); err == nil && info.Size() > seen {
					bar.Add(info.Size() - seen)
					seen = info.Size()
				}
				select {
				case <-stop:
					return
				case <-ticker.C:
				}
			}
		}()
	}
	result, err := r.m.Install(ctx, b, progress)
	close(stop)
	// Install calls progress only once it starts a download.
	if started {
		<-watched
	}
	if bar != nil {
		bar.Finish()
	}
	return result, err
}

func (r *phpRun) uninstall(args []string) error {
	line, err := r.lineArg(args, "uninstall")
	if err != nil {
		return err
	}
	set := r.c.Input.OptionString("set")
	detail := "uninstall  " + line
	if set != "" {
		detail += " --set " + set
	}
	r.header(detail)
	global, hasGlobal, err := r.m.Global()
	if err != nil {
		return err
	}
	if hasGlobal && global.Line == line && (set == "" || set == global.Set) {
		what := "PHP " + line + " · " + global.Set
		return r.fail(ui.Failure("<error>"+ui.Escape("PHP "+line+" ("+global.Set+") is the global PHP, set in "+r.m.GlobalFile()+". Nothing was removed.")+"</error>",
			ui.Escape(what+" is in use"), ui.Escape("It is the global PHP, set in "+r.path(r.m.GlobalFile())+". Pico removed nothing.")).
			WithTry("pico php use system <pico-muted>then uninstall it</pico-muted>"))
	}
	pinned, err := r.m.Resolve(getwd(r.c.Env), "", r.c.Env.Getenv)
	if err == nil && pinned.Source != phpinstall.FromGlobal && pinned.Managed() && pinned.Build.Line == line && (set == "" || set == pinned.Set) {
		what := "PHP " + line + " · " + pinned.Set
		return r.fail(ui.Failure("<error>"+ui.Escape("PHP "+line+" ("+pinned.Set+") is this project's PHP, pinned in "+pinned.File+". Nothing was removed.")+"</error>",
			ui.Escape(what+" is in use"), ui.Escape("This project pins it in "+r.path(pinned.File)+". Pico removed nothing.")).
			WithTry("pico php pin --unset <pico-muted>then uninstall it</pico-muted>"))
	}
	sizes := map[string]int64{}
	if installed, err := r.m.Installed(); err == nil {
		for _, b := range installed {
			sizes[b.Dir] = dirSize(b.Dir)
		}
	}
	removed, err := r.m.Uninstall(line, set)
	if err != nil {
		return err
	}
	if len(removed) == 0 {
		what, plain := "PHP "+line, "PHP "+line
		if set != "" {
			what, plain = what+" · "+set, plain+" ("+set+")"
		}
		return r.fail(ui.Failure("<error>"+ui.Escape(plain+" is not installed.")+"</error>",
			ui.Escape(what+" is not installed"), "Nothing was removed.").WithTry("pico php list --installed"))
	}
	var freed int64
	for _, b := range removed {
		freed += sizes[b.Dir]
		r.step("Removed PHP "+b.Version+" · "+b.Set, "Removed PHP "+b.Version+" ("+b.Set+")")
	}
	if r.view != nil {
		r.view.addSummary(badge("pico-success", checkMark(r.c.IO)+" "+ui.Count(len(removed), "build")+" removed"), diskSize(freed)+" freed")
		r.view.flush()
	}
	return nil
}

func setFlag(set string) string {
	if set == phpinstall.Sets[0] {
		return ""
	}
	return " --set " + set
}

// phpRow is one row of pico php list.
type phpRow struct {
	line, set, patch, status, usedBy, path string
	size                                   int64
	update                                 string
}

func (r *phpRun) list() error {
	onlyInstalled, onlyUninstalled := r.c.Input.OptionBool("installed"), r.c.Input.OptionBool("uninstalled")
	if onlyInstalled && onlyUninstalled {
		return consoleErrorf("Use --installed or --uninstalled, not both.").titled("Use --installed or --uninstalled, not both")
	}
	detail := "list  " + r.m.Platform
	switch {
	case onlyInstalled:
		detail = "list --installed  " + r.m.Platform
	case onlyUninstalled:
		detail = "list --uninstalled  " + r.m.Platform
	}
	r.header(detail)
	installed, err := r.m.Installed()
	if err != nil {
		return err
	}
	global, hasGlobal, err := r.m.Global()
	if err != nil {
		return err
	}
	// The index adds the available builds and newer patches. --installed works without it.
	latest := map[string]phpinstall.Build{}
	var notBuilt []string
	var indexErr error
	ctx := r.c.Ctx
	for _, set := range phpinstall.Sets {
		lines, err := r.m.Lines(ctx, set)
		if err != nil {
			indexErr = err
			break
		}
		for _, line := range lines {
			b, err := r.m.Latest(ctx, set, line)
			var nb *phpinstall.NotBuiltError
			if errors.As(err, &nb) {
				notBuilt = append(notBuilt, line+" "+set)
				continue
			}
			if err != nil {
				indexErr = err
				break
			}
			latest[line+" "+set] = b
		}
	}
	if indexErr != nil && !onlyInstalled {
		return indexErr
	}
	var installedRows, availableRows []phpRow
	have := map[string]bool{}
	for _, b := range installed {
		have[b.Line+" "+b.Set] = true
		row := phpRow{line: b.Line, set: b.Set, patch: b.Version, status: "installed", path: b.Dir}
		if hasGlobal && global.Line == b.Line && global.Set == b.Set {
			row.usedBy = "global"
		}
		if pinned, ok := r.projectChoice(); ok && pinned.Build.Dir == b.Dir {
			row.usedBy = "project"
		}
		if newest, ok := latest[b.Line+" "+b.Set]; ok && newest.Version != b.Version {
			row.update, row.status = newest.Version, "update"
		}
		installedRows = append(installedRows, row)
	}
	lines := map[string]bool{}
	for key := range latest {
		lines[strings.Fields(key)[0]] = true
	}
	sortedLines := make([]string, 0, len(lines))
	for line := range lines {
		sortedLines = append(sortedLines, line)
	}
	slices.SortFunc(sortedLines, func(a, b string) int { return phpinstall.CompareVersions(b, a) })
	for _, line := range sortedLines {
		for _, set := range phpinstall.Sets {
			if b, ok := latest[line+" "+set]; ok && !have[line+" "+set] {
				availableRows = append(availableRows, phpRow{line: line, set: set, patch: b.Version, status: "available", size: b.Size})
			}
		}
	}
	if onlyInstalled {
		availableRows = nil
	}
	if onlyUninstalled {
		installedRows = nil
	}
	if r.view == nil {
		return r.plainList(append(installedRows, availableRows...))
	}
	r.drawList(installedRows, availableRows, notBuilt, onlyInstalled, onlyUninstalled)
	return nil
}

func (r *phpRun) plainList(rows []phpRow) error {
	table := [][]string{{"version", "set", "patch", "status", "used by", "path"}}
	for _, row := range rows {
		table = append(table, []string{row.line, row.set, row.patch, row.status, or(row.usedBy, "-"), or(row.path, "-")})
	}
	for _, line := range ui.CompactTable(table) {
		r.c.IO.Write(ui.Escape(strings.TrimRight(line, " ")))
	}
	return nil
}

func or(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func (r *phpRun) drawList(installed, available []phpRow, notBuilt []string, onlyInstalled, onlyUninstalled bool) {
	v := r.view
	updates := 0
	var update phpRow
	if len(installed) > 0 {
		rows := make([]reportRow, 0, len(installed))
		for _, row := range installed {
			state := ""
			switch {
			case row.update != "":
				state = "<pico-warning>↑ " + ui.Escape(row.update) + "</pico-warning>"
				updates++
				update = row
			case row.usedBy != "":
				state = "<pico-success>● " + row.usedBy + "</pico-success>"
			}
			rows = append(rows, reportRow{cells: []string{row.line, row.set, row.patch, state, "<pico-muted>" + ui.Escape(r.path(row.path)) + "</pico-muted>"}})
		}
		v.section("Installed", rows)
	}
	if len(available) > 0 {
		rows := make([]reportRow, 0, len(available))
		for _, row := range available {
			rows = append(rows, reportRow{cells: []string{row.line, row.set, row.patch, "", "<pico-muted>" + diskSize(row.size) + "</pico-muted>"}})
		}
		v.section("Available", rows)
	}
	intelMac := r.m.Platform == "macos-x86_64"
	if len(notBuilt) > 0 && !onlyInstalled && intelMac {
		rows := []reportRow{}
		for _, set := range phpinstall.Sets {
			count := 0
			for _, key := range notBuilt {
				if strings.HasSuffix(key, " "+set) {
					count++
				}
			}
			if count > 0 {
				rows = append(rows, reportRow{cells: []string{"", set, "", "", "<pico-muted>no " + r.m.Platform + " build</pico-muted>"}})
			}
		}
		v.section("Not built for this machine", rows)
	}
	if !onlyUninstalled {
		v.addSummary(badge("pico-success", fmt.Sprintf("%d installed", len(installed))))
		if updates > 0 {
			v.addSummary(ui.Count(updates, "update"))
		}
	}
	if !onlyInstalled {
		v.addSummary(fmt.Sprintf("%d available", len(available)))
	}
	switch {
	case intelMac && !onlyInstalled:
		v.card(ui.Card{Tone: ui.ToneNote, Title: "Pico uses the system PHP on Intel Macs",
			Body: []string{"StaticPHP builds only the minimal set for Intel Macs, which has no curl, openssl or PDO. Pico runs the php on your PATH unless you choose a minimal build."},
			Try:  []string{"brew install php"}})
	case updates == 1:
		v.card(ui.Card{Tone: ui.ToneNote, Title: ui.Escape("PHP " + update.update + " is out"),
			Body: []string{ui.Escape("Installing the line again moves it to the newest patch and removes " + update.patch + ".")},
			Try:  []string{"pico php install " + update.line + setFlag(update.set)}})
	case updates > 1:
		v.card(ui.Card{Tone: ui.ToneNote, Title: "Newer patches are out",
			Body: []string{"Installing a line again moves it to the newest patch and removes the older one."},
			Try:  []string{"pico php install " + update.line + setFlag(update.set)}})
	case len(installed) == 0 && !onlyUninstalled:
		body := "Pico runs the php on your PATH."
		if path, err := exec.LookPath("php"); err == nil {
			body = "Pico runs the php on your PATH: <pico-name>" + ui.Escape(r.path(path)) + "</pico-name>."
		}
		v.card(ui.Card{Tone: ui.ToneNote, Title: "Pico has installed no PHP yet", Body: []string{body},
			Try: []string{"pico php install " + newestLine(available), "pico php list --uninstalled <pico-muted>for every build</pico-muted>"}})
	}
	v.flush()
}

func newestLine(rows []phpRow) string {
	if len(rows) == 0 {
		return "8.4"
	}
	return rows[0].line
}

// projectChoice is the installed build the current folder pins with pico.config.yaml or .php-version.
func (r *phpRun) projectChoice() (phpinstall.Resolution, bool) {
	pinned, err := r.m.Resolve(getwd(r.c.Env), "", r.c.Env.Getenv)
	return pinned, err == nil && pinned.Managed() && (pinned.Source == phpinstall.FromProject || pinned.Source == phpinstall.FromFile)
}

// infoTarget is the build pico php info describes: the one named, or the current folder's choice. It
// also names what chose it, and the file that records the choice.
func (r *phpRun) infoTarget(args []string) (choice phpinstall.Choice, chosenBy, file string, err error) {
	global, hasGlobal, err := r.m.Global()
	if err != nil {
		return phpinstall.Choice{}, "", "", err
	}
	pinned, isPinned := r.projectChoice()
	if len(args) == 0 {
		if isPinned {
			return phpinstall.Choice{Line: pinned.Build.Line, Set: pinned.Set}, "project", pinned.File, nil
		}
		if !hasGlobal {
			return phpinstall.Choice{}, "", "", r.fail(ui.Failure("<error>No PHP is chosen. Name a version, such as \"pico php info 8.4\".</error>",
				"No PHP is chosen", "Pico runs the php on your PATH. Name a version to see its build.").WithTry("pico php info 8.4", "pico php list"))
		}
		return global, "global", r.m.GlobalFile(), nil
	}
	line, err := r.lineArg(args, "info")
	if err != nil {
		return phpinstall.Choice{}, "", "", err
	}
	choice = phpinstall.Choice{Line: line, Set: r.set()}
	switch {
	case isPinned && pinned.Build.Line == line && pinned.Set == choice.Set:
		return choice, "project", pinned.File, nil
	case hasGlobal && global == choice:
		return choice, "global", r.m.GlobalFile(), nil
	}
	return choice, "", "", nil
}

func (r *phpRun) info(args []string) error {
	choice, chosenBy, chosenFile, err := r.infoTarget(args)
	if err != nil {
		return err
	}
	r.header("info  " + choice.Line + " " + choice.Set)
	ctx := r.c.Ctx
	build, installed, err := r.m.Find(choice)
	if err != nil {
		return err
	}
	if !installed {
		b, err := r.m.Latest(ctx, choice.Set, choice.Line)
		if err != nil {
			return r.latestError(err, choice.Line, choice.Set)
		}
		if r.view == nil {
			r.c.IO.Write(ui.Escape(strings.Join([]string{"version: " + b.Version, "set: " + b.Set, "installed: no",
				"download: " + b.URL, fmt.Sprintf("size: %d", b.Size), "sha256: " + b.SHA256,
				"extensions: " + strings.Join(b.Extensions, " ")}, "\n")))
			return nil
		}
		r.view.section("PHP "+b.Version, []reportRow{
			{cells: []string{"Set", b.Set}},
			{cells: []string{"Download", diskSize(b.Size) + "  <pico-muted>" + ui.Escape(b.File) + "</pico-muted>"}},
		})
		r.view.textSection(fmt.Sprintf("Extensions · %d, from the build list", len(b.Extensions)), []string{
			ui.Escape(strings.Join(b.Extensions, ", ")),
			"<pico-muted>The build may add a few more, such as igbinary and msgpack. Installing lists them exactly.</pico-muted>",
		})
		r.view.addSummary("not installed", ui.Count(len(b.Extensions), "extension"))
		r.view.card(ui.Card{Tone: ui.ToneNote, Title: "Not installed", Try: []string{"pico php install " + choice.Line + setFlag(choice.Set)}})
		r.view.flush()
		return nil
	}
	modules, err := r.modules(ctx, build.Binary())
	if err != nil {
		return err
	}
	var size int64
	if info, err := os.Stat(build.Binary()); err == nil {
		size = info.Size()
	}
	if r.view == nil {
		r.c.IO.Write(ui.Escape(strings.Join([]string{"version: " + build.Version, "set: " + build.Set, "binary: " + build.Binary(),
			"php.ini: " + r.m.IniFile(), "chosen by: " + or(chosenBy, "-"), fmt.Sprintf("size: %d", size),
			"extensions: " + strings.Join(modules, " ")}, "\n")))
		return nil
	}
	rows := []reportRow{
		{cells: []string{"Set", build.Set}},
		{cells: []string{"Binary", "<pico-name>" + ui.Escape(r.path(build.Binary())) + "</pico-name>"}},
		{cells: []string{"php.ini", "<pico-name>" + ui.Escape(r.path(r.m.IniFile())) + "</pico-name>"}},
	}
	if chosenBy != "" {
		rows = append(rows, reportRow{cells: []string{"Chosen by", chosenBy + "  <pico-muted>" + ui.Escape(r.path(chosenFile)) + "</pico-muted>"}})
	}
	rows = append(rows, reportRow{cells: []string{"Size", diskSize(size)}})
	r.view.section("PHP "+build.Version, rows)
	lines := []string{ui.Escape(strings.Join(modules, ", "))}
	if missing := r.missingFromSet(ctx, build, modules); len(missing) > 0 {
		lines = append(lines, "<pico-muted>Not in this set: "+ui.Escape(strings.Join(missing, ", "))+"</pico-muted>")
	}
	r.view.textSection(fmt.Sprintf("Extensions · %d", len(modules)), lines)
	r.view.addSummary(badge("pico-success", "● installed"), ui.Count(len(modules), "extension"))
	if chosenBy != "" {
		r.view.addSummary(chosenBy)
	}
	r.view.flush()
	return nil
}

// modules lists what php -m prints, without its section headers.
func (r *phpRun) modules(ctx context.Context, php string) ([]string, error) {
	cmd := exec.CommandContext(ctx, php, "-m") // #nosec G204 -- a build Pico installed.
	cmd.Env = append(os.Environ(), r.m.Env()...)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("running %s -m: %w", php, err)
	}
	var modules []string
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "[") && !slices.Contains(modules, line) {
			modules = append(modules, line)
		}
	}
	slices.SortFunc(modules, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	return modules, nil
}

// notableExtensions are the bulk extensions projects often need, which info names when a build lacks them.
var notableExtensions = []string{"intl", "sodium", "opcache", "readline", "mysqli", "xsl", "imagick", "ldap"}

// missingFromSet names the notable extensions bulk builds that this build lacks, and the two no set has.
func (r *phpRun) missingFromSet(ctx context.Context, build phpinstall.Installed, modules []string) []string {
	have := map[string]bool{}
	for _, m := range modules {
		have[strings.ToLower(strings.ReplaceAll(m, " ", "_"))] = true
	}
	var missing []string
	if bulk, err := r.m.Latest(ctx, "bulk", build.Line); err == nil && build.Set != "bulk" {
		for _, e := range bulk.Extensions {
			if !have[e] && slices.Contains(notableExtensions, e) {
				missing = append(missing, e)
			}
		}
	}
	return append(missing, "xdebug", "pcov")
}

func (r *phpRun) ini(args []string) error {
	switch {
	case r.c.Input.OptionBool("edit"):
		return r.editIni()
	case r.c.Input.OptionBool("all"):
		return r.allIni()
	case r.c.Input.OptionBool("unset"):
		if len(args) != 1 {
			return consoleErrorf("pico php ini --unset needs one setting, such as memory_limit.").titled("Name the setting to remove", "Such as <pico-name>pico php ini --unset memory_limit</pico-name>.")
		}
		return r.unsetIni(args[0])
	case len(args) == 0:
		return r.showIni()
	case len(args) == 2:
		return r.setIni(args[0], args[1])
	}
	return consoleErrorf("pico php ini takes a setting and its value, such as memory_limit 512M.").
		titled("Name a setting and its value", "Such as <pico-name>pico php ini memory_limit 512M</pico-name>.")
}

func (r *phpRun) showIni() error {
	r.header("ini")
	if err := r.m.EnsureIni(); err != nil {
		return err
	}
	settings, err := r.m.Settings()
	if err != nil {
		return err
	}
	effective := phpinstall.Effective(settings)
	if r.view == nil {
		r.c.IO.Write(ui.Escape("php.ini: " + r.m.IniFile()))
		r.c.IO.Write(ui.Escape("conf.d: " + r.m.ConfDir()))
		for _, s := range effective {
			line := s.Key + " = " + s.Value
			if s.File != r.m.IniFile() {
				line += " (conf.d/" + filepath.Base(s.File) + ")"
			}
			r.c.IO.Write(ui.Escape(line))
		}
		return nil
	}
	if len(effective) > 0 {
		rows := make([]reportRow, 0, len(effective))
		for _, s := range effective {
			value := ui.Escape(s.Value)
			if s.File != r.m.IniFile() {
				value += "  <pico-muted>conf.d/" + ui.Escape(filepath.Base(s.File)) + "</pico-muted>"
			}
			rows = append(rows, reportRow{cells: []string{ui.Escape(s.Key), value}})
		}
		r.view.section("Settings", rows)
	}
	confFiles, _ := filepath.Glob(filepath.Join(r.m.ConfDir(), "*.ini"))
	r.view.section("Files", []reportRow{
		{cells: []string{"php.ini", "<pico-name>" + ui.Escape(r.path(r.m.IniFile())) + "</pico-name>"}},
		{cells: []string{"conf.d", "<pico-name>" + ui.Escape(r.path(r.m.ConfDir())+"/") + "</pico-name>  <pico-muted>" + ui.Count(len(confFiles), "file") + "</pico-muted>"}},
	})
	if len(effective) == 0 {
		r.view.addSummary("0 settings", "PHP's defaults apply")
		r.view.card(ui.Card{Tone: ui.ToneNote, Title: "No PHP settings yet",
			Body: []string{"Every PHP Pico installed reads this php.ini and the files in conf.d/. Pico adds no settings of its own."},
			Try:  []string{"pico php ini memory_limit 512M", "pico php ini --edit", "pico php ini --all <pico-muted>every setting PHP uses</pico-muted>"}})
	} else {
		r.view.addSummary(ui.Count(len(effective), "setting"), "every PHP Pico installed")
		r.view.card(ui.Card{Tone: ui.ToneNote, Title: "Change a setting",
			Try: []string{"pico php ini memory_limit 512M", "pico php ini --unset " + ui.Escape(effective[0].Key),
				"pico php ini --edit <pico-muted>opens php.ini in your editor</pico-muted>", "pico php ini --all <pico-muted>every setting PHP uses</pico-muted>"}})
	}
	r.view.flush()
	return nil
}

func (r *phpRun) setIni(key, value string) error {
	r.header("ini  " + key + " " + value)
	ctx := r.c.Ctx
	builds, err := r.m.Installed()
	if err != nil {
		return err
	}
	known, keys := false, map[string]bool{}
	var before []string
	for _, b := range builds {
		defaults, err := r.m.Defaults(ctx, b.Binary(), false)
		if err != nil {
			return err
		}
		known = known || defaults.Has(key)
		for _, k := range defaults.Keys() {
			keys[k] = true
		}
		warnings, err := r.m.StartupWarnings(ctx, b.Binary())
		if err != nil {
			return err
		}
		before = append(before, warnings)
	}
	extensionKey := strings.Contains(key, ".") && !knownPrefix(keys, key)
	if len(builds) > 0 && !known && !extensionKey {
		body := "No PHP that Pico installed knows it."
		composer := "PHP has no setting \"" + key + "\"."
		try := []string{"pico php ini --all <pico-muted>lists every setting</pico-muted>"}
		if suggestion := closest(key, keys); suggestion != "" {
			body += " Did you mean <pico-name>" + ui.Escape(suggestion) + "</pico-name>?"
			composer += " Did you mean \"" + suggestion + "\"?"
			try = append([]string{"pico php ini " + ui.Escape(suggestion) + " " + ui.Escape(value)}, try...)
		}
		return r.fail(ui.Failure("<error>"+ui.Escape(composer+" Nothing was saved.")+"</error>",
			"PHP has no setting "+ui.Escape(key), body+" Nothing was saved.").WithTry(try...))
	}
	old := ""
	if settings, err := r.m.Settings(); err == nil {
		for _, s := range phpinstall.Effective(settings) {
			if s.Key == key {
				old = s.Value
			}
		}
	}
	previous, err := r.m.SetIni(key, value)
	if err != nil {
		return err
	}
	for i, b := range builds {
		// -d applies the value after every ini file, so a conf.d file that sets the key can't hide it.
		warnings, err := r.m.StartupWarnings(ctx, b.Binary(), key+"="+value)
		if err != nil {
			continue
		}
		added := newLines(warnings, before[i])
		if len(added) == 0 {
			continue
		}
		if err := r.m.RestoreIni(previous); err != nil {
			return err
		}
		message := phpWarning(added[0])
		return r.fail(ui.Failure("<error>"+ui.Escape("PHP rejected "+key+" = "+value+": "+message+". php.ini was not changed.")+"</error>",
			ui.Escape("PHP rejected "+key+" = "+value),
			"PHP "+ui.Escape(b.Version)+" said: <pico-muted>"+ui.Escape(message)+"</pico-muted>", "Pico put php.ini back as it was.").
			WithTry("pico php ini --all <pico-muted>shows the values PHP uses</pico-muted>"))
	}
	if r.view == nil {
		r.c.IO.WriteError(ui.Escape("Saved " + key + " = " + value + " to " + r.m.IniFile()))
	} else {
		was := ""
		if old != "" {
			was = "  (was " + old + ")"
		}
		r.step(key+" = "+value+was, "")
		r.view.addSummary(badge("pico-success", checkMark(r.c.IO)+" Saved to php.ini"))
	}
	if settings, err := r.m.Settings(); err == nil {
		for _, s := range phpinstall.Effective(settings) {
			if s.Key == key && s.File != r.m.IniFile() {
				r.warnNotice("<warning>"+ui.Escape(s.File+" also sets "+key+", so it stays "+s.Value+".")+"</warning>",
					ui.Escape("conf.d/"+filepath.Base(s.File)+" also sets "+key),
					"PHP reads conf.d/ after php.ini, so "+ui.Escape(key)+" stays <pico-name>"+ui.Escape(s.Value)+"</pico-name>. Remove the line from "+ui.Escape(r.path(s.File))+" to use "+ui.Escape(value)+".")
			}
		}
	}
	switch {
	case len(builds) == 0:
		r.warnNotice("<warning>No PHP is installed to check "+ui.Escape(key)+" against.</warning>", "Pico could not check this setting",
			"No PHP is installed yet, so the key and value are saved unchecked.")
	case !known:
		extension, _, _ := strings.Cut(key, ".")
		r.warnNotice("<warning>"+ui.Escape("No installed PHP uses "+key+".")+"</warning>", "No installed PHP uses this setting yet",
			ui.Escape("None of your builds has the "+extension+" extension, so they ignore "+key+"."))
	}
	if r.view != nil {
		r.view.flush()
	}
	return nil
}

// warnNotice adds a warning card to the view, or prints Composer-style text without one.
func (r *phpRun) warnNotice(composer, title string, body ...string) {
	if r.view != nil {
		r.view.card(ui.Card{Tone: ui.ToneWarning, Title: title, Body: body})
		return
	}
	ui.Report(r.c.IO, ui.Normal, ui.Warning(composer, title, body...))
}

// knownPrefix reports whether a key's extension prefix, such as date in date.timezone, names settings
// the builds have, which makes an unknown key under it a typo.
func knownPrefix(keys map[string]bool, key string) bool {
	prefix, _, _ := strings.Cut(key, ".")
	for k := range keys {
		if strings.HasPrefix(k, prefix+".") {
			return true
		}
	}
	return false
}

// closest is the known key with the smallest edit distance, when it is close enough to be a typo.
func closest(key string, keys map[string]bool) string {
	best, distance := "", len(key)/3+1
	for k := range keys {
		if d := levenshtein(key, k); d < distance || (d == distance && best != "" && k < best) {
			best, distance = k, d
		}
	}
	return best
}

// newLines are the non-empty lines of now that before lacks.
func newLines(now, before string) []string {
	seen := map[string]bool{}
	for _, line := range strings.Split(before, "\n") {
		seen[strings.TrimSpace(line)] = true
	}
	var added []string
	for _, line := range strings.Split(now, "\n") {
		if line = strings.TrimSpace(line); line != "" && !seen[line] {
			added = append(added, line)
		}
	}
	return added
}

// phpWarning is the first startup warning without PHP's prefix and location.
func phpWarning(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		line = strings.TrimPrefix(line, "PHP ")
		line = strings.TrimPrefix(line, "Warning: ")
		line = strings.TrimSuffix(line, " in Unknown on line 0")
		if _, after, ok := strings.Cut(line, " setting. "); ok {
			line = after
		}
		if cut, _, ok := strings.Cut(line, ", interpreting as"); ok {
			line = cut
		}
		return line
	}
	return strings.TrimSpace(text)
}

func (r *phpRun) unsetIni(key string) error {
	r.header("ini --unset  " + key)
	_, removed, err := r.m.UnsetIni(key)
	if err != nil {
		return err
	}
	if !removed {
		return r.fail(ui.Failure("<error>"+ui.Escape("php.ini does not set "+key+".")+"</error>",
			"php.ini does not set "+ui.Escape(key), "Nothing was changed.").WithTry("pico php ini <pico-muted>shows what php.ini sets</pico-muted>"))
	}
	if r.view == nil {
		r.c.IO.WriteError(ui.Escape("Removed " + key + " from " + r.m.IniFile()))
		return nil
	}
	r.step("Removed "+key, "")
	r.view.addSummary(badge("pico-success", checkMark(r.c.IO)+" Saved php.ini"), "PHP's default applies")
	r.view.flush()
	return nil
}

func (r *phpRun) editIni() error {
	if err := r.m.EnsureIni(); err != nil {
		return err
	}
	editor := findEditor(r.c.Env)
	if editor == "" {
		return r.fail(ui.Failure("<error>No editor found. Set EDITOR, or edit "+ui.Escape(r.m.IniFile())+" directly.</error>",
			"No editor found", "Set <pico-name>EDITOR</pico-name>, or edit "+ui.Escape(r.path(r.m.IniFile()))+" directly.").
			WithTry("EDITOR=nano pico php ini --edit"))
	}
	shell := editorCommand(r.c.Ctx, editor+" "+script.Escape(r.m.IniFile()))
	shell.Stdin, shell.Stdout, shell.Stderr = r.c.Env.Stdin, r.c.Env.Stdout, r.c.Env.Stderr
	_ = shell.Run()
	return nil
}

func (r *phpRun) allIni() error {
	ctx := r.c.Ctx
	builds, err := r.m.Installed()
	if err != nil {
		return err
	}
	if len(builds) == 0 {
		return r.fail(ui.Failure("<error>No PHP is installed. Install one to list its settings.</error>",
			"No PHP is installed", "pico php ini --all lists the settings of a PHP Pico installed.").WithTry("pico php install 8.4"))
	}
	build := builds[0]
	if global, ok, err := r.m.Global(); err == nil && ok {
		if b, found, _ := r.m.Find(global); found {
			build = b
		}
	}
	r.header("ini --all  PHP " + build.Version + " · " + build.Set)
	if err := r.m.EnsureIni(); err != nil {
		return err
	}
	current, err := r.m.Defaults(ctx, build.Binary(), true)
	if err != nil {
		return err
	}
	defaults, err := r.m.Defaults(ctx, build.Binary(), false)
	if err != nil {
		return err
	}
	settings, err := r.m.Settings()
	if err != nil {
		return err
	}
	mine := map[string]phpinstall.Setting{}
	for _, s := range phpinstall.Effective(settings) {
		mine[s.Key] = s
	}
	defaultValue := map[string]string{}
	for _, values := range defaults {
		for _, v := range values {
			defaultValue[v.Key] = v.Value
		}
	}
	extensions := make([]string, 0, len(current))
	for e := range current {
		extensions = append(extensions, e)
	}
	slices.SortFunc(extensions, func(a, b string) int {
		if (a == "Core") != (b == "Core") {
			if a == "Core" {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	total, yours := 0, 0
	for _, e := range extensions {
		values := current[e]
		slices.SortFunc(values, func(a, b phpinstall.IniValue) int { return strings.Compare(a.Key, b.Key) })
		rows := make([]reportRow, 0, len(values))
		for _, v := range values {
			total++
			s, set := mine[v.Key]
			if r.view == nil {
				line := v.Key + " = " + v.Value
				if set {
					line += " (" + sourceName(r.m, s.File) + ")"
				}
				r.c.IO.Write(ui.Escape(line))
				continue
			}
			value := ui.Escape(v.Value)
			switch {
			case !v.Set:
				value = "<pico-muted>not set</pico-muted>"
			case v.Value == "":
				value = "<pico-muted>empty</pico-muted>"
			}
			cells := []string{ui.Escape(v.Key), value}
			if set {
				yours++
				cells[1] = "<pico-success>" + ui.Escape(v.Value) + "</pico-success>"
				cells = append(cells, "<pico-success>● "+ui.Escape(sourceName(r.m, s.File))+"</pico-success>  <pico-muted>was "+ui.Escape(or(defaultValue[v.Key], "empty"))+"</pico-muted>")
			}
			rows = append(rows, reportRow{cells: cells})
		}
		if r.view != nil {
			r.view.section(fmt.Sprintf("%s · %d", e, len(values)), rows)
		}
	}
	if r.view != nil {
		r.view.addSummary(ui.Count(total, "setting"), badge("pico-success", fmt.Sprintf("%d yours", yours)), ui.Count(len(extensions), "extension"))
		r.view.flush()
	}
	return nil
}

func sourceName(m *phpinstall.Manager, file string) string {
	if file == m.IniFile() {
		return "php.ini"
	}
	return "conf.d/" + filepath.Base(file)
}
