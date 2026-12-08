package ui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// glyphs are the symbols of the command view, with ASCII fallbacks.
type glyphs struct {
	ok, fail, warn, dot, arrow, detail                    string
	install, upgrade, downgrade, remove, alias, reinstall string
}

var (
	unicodeGlyphs = glyphs{ok: "✓", fail: "✗", warn: "!", dot: "·", arrow: "→", detail: "›",
		install: "+", upgrade: "↑", downgrade: "↓", remove: "−", alias: "~", reinstall: "↻"}
	asciiGlyphs = glyphs{ok: "ok", fail: "x", warn: "!", dot: "-", arrow: "->", detail: ">",
		install: "+", upgrade: "^", downgrade: "v", remove: "-", alias: "~", reinstall: "*"}
)

// CommandView draws a dependency command in Pico's design: a header, step lines, aligned package
// rows and a closing summary. Composer's lines for the same events stay the plain output.
type CommandView struct {
	io      *IO
	command string
	// Detail follows the command name in the header, such as the lock file install reads.
	Detail string
	g      glyphs
	start  time.Time
	now    func() time.Time

	mu      sync.Mutex
	summary string
	started bool
	failed  bool
	closed  bool
	// pending is a step that started and is printed as done, or failed, when the next line comes.
	pending string
	heading string
	rows    []PackageRow
	// lockRows are the rows of the lock list, so an install that repeats them prints one line instead.
	lockRows      []PackageRow
	inPackages    bool
	lockUnchanged bool
	installs      int
	updates       int
	removals      int
	reinstalled   int
	patchWritten  bool
	installed     bool
	// prefetched is set when the install only fetched packages, as --download-only does.
	prefetched bool
	upToDate   bool
	// patched are the packages whose patches were applied, noted on their rows.
	patched map[string]bool
	// later are steps printed after the open list, such as a written patches lock.
	later []string
	// live is the status line on a terminal, nil when lines print as they come. liveCtx starts it again
	// after a Pause.
	live     *live
	liveCtx  context.Context
	opsDone  int
	opsTotal int
	// fromStore and downloaded count the packages whose files the store already had, or that were fetched.
	fromStore, downloaded int
	// warnings wait for the next line, so the warnings of one step share a card.
	warnings []Card
	// warned holds the warnings already shown, so a repeated one, such as a host's plain-http warning, shows once.
	warned shownWarnings
	// afterCard puts a blank line between a card and the line that follows it.
	afterCard bool
	// closing are cards drawn at the end of a run that worked, such as the next step after patch.
	closing []Card
	// onLine receives each printed line while a no-op install is recorded.
	onLine func(text string)
}

// RecordLines passes every line the view prints to record until the returned function is called.
func (v *CommandView) RecordLines(record func(text string)) func() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.onLine = record
	return func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		v.flush()
		v.onLine = nil
	}
}

// StartLive shows the step in progress under the view's lines until Close.
func (v *CommandView) StartLive(ctx context.Context) {
	v.liveCtx = ctx
	v.live = startLive(ctx, v.io)
}

// Pause prints what waits for the next line and stops the live status line, so a child process can write
// to the terminal. The returned function starts the status line again.
func (v *CommandView) Pause() func() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.flushRows()
	if len(v.warnings) > 0 {
		v.emit("")
	}
	if v.live == nil || v.closed {
		return func() {}
	}
	v.live.stop()
	v.live = nil
	v.endCard()
	return func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		if !v.closed {
			v.live = startLive(v.liveCtx, v.io)
		}
	}
}

func (v *CommandView) status(text string) {
	if v.live != nil {
		v.live.status(liveStatus{text: text, done: v.opsDone, total: v.opsTotal})
	}
}

// NewCommandView draws command's output on o's stderr.
func NewCommandView(o *IO, command string) *CommandView {
	g := unicodeGlyphs
	if o.ASCII {
		g = asciiGlyphs
	}
	v := &CommandView{io: o, command: command, g: g, start: time.Now(), now: time.Now}
	// Warnings held while the project loaded print under the view's header.
	for _, card := range o.TakeWarnings() {
		v.notice(card)
	}
	return v
}

// Event implements View.
func (v *CommandView) Event(e Event) {
	v.mu.Lock()
	defer v.mu.Unlock()
	switch e.Kind {
	case EventLoadingRepositories:
		v.status("Loading repositories")
		return
	case EventResolving:
		v.status("Resolving dependencies")
		return
	case EventDownloading, EventPatchesResolving, EventAuditSkipped:
		return
	case EventFetched:
		if e.FromStore {
			v.fromStore++
		} else {
			v.downloaded++
		}
		return
	case EventPackageOperation:
		v.opsDone++
		v.status("Installing packages")
		if last := len(v.rows) - 1; last >= 0 && v.rows[last].Action == ActionRemove && v.rows[last].Name == e.Row.Name && e.Row.Action == ActionInstall {
			e.Row.Action = ActionReinstall
			v.rows[last] = e.Row
			v.reinstalled++
			return
		}
		if e.Row.Action == ActionReinstall {
			v.reinstalled++
		}
		v.rows = append(v.rows, e.Row)
		return
	case EventLockOperation:
		v.rows = append(v.rows, e.Row)
		return
	case EventPatching:
		v.status("Patching " + Format(e.Text, false)[len("  - Patching "):])
		return
	case EventPatched:
		if v.patched == nil {
			v.patched = map[string]bool{}
		}
		v.patched[e.Row.Name] = true
		return
	case EventPatchesLock:
		verb := " updated"
		if e.Dev {
			verb = " created"
		}
		v.later = append(v.later, e.File+verb)
		return
	}
	if e.Kind == EventScript {
		// The autoloader's step stays open around its dump events; a command event follows the steps before it.
		if strings.HasSuffix(e.ScriptEvent, "-cmd") {
			v.flush()
		} else {
			v.flushRows()
		}
		v.line("  <pico-accent>" + v.g.detail + "</pico-accent> <pico-name>" + Escape(e.ScriptEvent) + "</pico-name> <pico-muted>" + Escape(e.Script) + "</pico-muted>")
		return
	}
	v.flush()
	switch e.Kind {
	case EventPatchFolder:
		v.step("Copied " + e.Row.Name + " to " + e.File)
		v.closing = append(v.closing, Card{Tone: ToneNote, Title: "Edit, then save the patch",
			Body: []string{Escape("Change the files in " + e.File + ".")}, Try: []string{Escape(e.Row.Note)}})
	case EventPatchWritten:
		v.step("Patch written to " + e.File)
		v.patchWritten = true
	case EventSolverProblems:
		v.failed = true
		v.solverProblems(e)
	case EventManifestUpdated:
		v.step(strings.TrimPrefix(e.File, "./") + " updated")
	case EventVersionChosen:
		v.step("Using " + e.Row.To + " for " + e.Row.Name)
	case EventRunningUpdate:
		v.line("  <pico-muted>" + v.g.detail + " " + Escape(Format(v.io.reworded(e.Text), false)) + "</pico-muted>")
	case EventLockUnchanged:
		v.lockUnchanged = true
		v.step("Lock file already matches the requirements")
	case EventLockOperations:
		v.heading = "Lock file " + v.g.dot + " " + v.counts(e)
	case EventLockWritten:
		if !v.lockUnchanged {
			v.step("Lock file written")
		}
	case EventInstallingFromLock:
		v.status("Reading the lock file")
	case EventPlatformChecked:
		v.status("Checking the platform")
		v.pending = "Lock file fits this platform"
	case EventNothingToInstall:
		v.upToDate = true
		v.step("Vendor folder is up to date")
	case EventPackageOperations:
		v.installed = true
		v.prefetched = e.DownloadOnly
		v.inPackages = true
		v.installs, v.updates, v.removals = e.Installs, e.Updates, e.Removals
		v.heading = "Changes " + v.g.dot + " " + v.counts(e)
		v.opsTotal = e.Installs + e.Updates + e.Removals
		v.status("Installing packages")
	case EventAutoload:
		v.opsTotal = 0
		v.status("Generating the autoloader")
		v.pending = "Autoloader generated"
		if e.Optimized {
			v.pending = "Optimized autoloader generated"
		}
	}
}

// Message implements View: warnings and errors get their symbol, verbose details are muted, and other
// lines keep Composer's text under the view's indent.
func (v *CommandView) Message(level Verbosity, message string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	message = v.io.reworded(message)
	trimmed := strings.TrimSpace(message)
	if trimmed == "" {
		return
	}
	if card, ok := taggedCard(trimmed); ok && level < Verbose {
		v.notice(card)
		return
	}
	v.flush()
	switch {
	case level >= Verbose:
		v.line("    <pico-muted>" + v.g.detail + " " + Escape(Format(trimmed, false)) + "</pico-muted>")
	default:
		v.commitPending()
		for part := range strings.SplitSeq(message, "\n") {
			v.line("  " + strings.TrimLeft(part, " "))
		}
	}
}

// Notice implements View: an error card ends the step that failed, and warnings wait so the warnings
// of one step share a card.
func (v *CommandView) Notice(level Verbosity, n Notice) {
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		v.io.notifyWithoutView(level, n)
		return
	}
	defer v.mu.Unlock()
	if level >= Verbose {
		v.flush()
		v.line("  " + detailLine(n.Card, v.io.ASCII))
		return
	}
	v.notice(n.Card)
}

func (v *CommandView) notice(card Card) {
	if card.Tone == ToneWarning {
		if v.warned.first(card) {
			v.warnings = append(v.warnings, card)
		}
		return
	}
	if card.Tone == ToneError {
		v.failed = true
	}
	v.flush()
	v.drawCard(card)
}

func (v *CommandView) drawCard(card Card) {
	v.emit("\n" + v.io.Scoped(card).Render(v.io.Width, v.io.ASCII, true) + "\n")
	v.afterCard = true
}

// Flush prints what waits for the next line: the open step, its rows and its warnings.
func (v *CommandView) Flush() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.flush()
	if len(v.warnings) > 0 {
		cards := v.warnings
		v.warnings = nil
		v.drawCard(mergedWarnings(cards))
	}
	// The live status line drops a blank line, so Pause prints it once the line has stopped.
	if v.live == nil {
		v.endCard()
	}
}

// endCard prints the blank line after a card, for what follows past the view, such as a question.
func (v *CommandView) endCard() {
	if !v.afterCard {
		return
	}
	v.print("\n")
	v.afterCard = false
	v.io.mu.Lock()
	v.io.afterCard, v.io.headerLast = true, false
	v.io.mu.Unlock()
}

// Replay prints the lines of a recorded no-op install, header included, and closes with the up-to-date
// summary.
func (v *CommandView) Replay(text string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.started, v.upToDate = true, true
	v.print(text)
}

// Close implements View: it ends the open list and prints the summary line.
func (v *CommandView) Close(failed bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return
	}
	v.closed = true
	v.failed = v.failed || failed
	v.flush()
	if len(v.warnings) > 0 {
		v.emit("")
	}
	if v.live != nil {
		defer v.live.stop()
	}
	// An error line alone, such as a symlink falling back to a copy, does not fail the command.
	if !v.started || failed {
		if v.afterCard {
			v.print("\n")
			// A card drawn after the view, such as a revert note, shares this blank line.
			v.io.afterCard, v.io.headerLast = true, false
		}
		return
	}
	if len(v.closing) > 0 && !v.installed && v.reinstalled == 0 {
		// The card says what comes next, which a bare "Done" would only repeat.
		for _, card := range v.closing {
			v.drawCard(card)
		}
		return
	}
	summary := "<pico-success>Done</pico-success>"
	type count struct {
		n    int
		text string
	}
	stored, downloaded := count{v.fromStore, "from the store"}, count{v.downloaded, "downloaded"}
	counts := []count{stored, downloaded}
	switch {
	case v.installed && v.prefetched:
		summary = "<pico-success>" + v.g.ok + " " + Count(v.installs+v.updates, "package") + " prefetched</pico-success>"
		// Nothing was installed, so a package the store had was already there.
		counts = []count{downloaded, {v.fromStore, "already in the store"}}
	case v.installed:
		// An update that reinstalls a package also counts it, so its counts come first.
		summary = v.summaryCounts()
	case v.patchWritten && v.reinstalled > 0:
		summary = "<pico-success>" + v.g.ok + " Patch applied</pico-success>"
	case v.reinstalled > 0:
		summary = "<pico-success>" + v.g.ok + " " + Count(v.reinstalled, "package") + " reinstalled</pico-success>"
	case v.upToDate:
		summary = "<pico-success>Up to date</pico-success>"
	}
	parts := []string{summary}
	for _, part := range counts {
		if part.n > 0 {
			parts = append(parts, "<pico-muted>"+strconv.Itoa(part.n)+" "+part.text+"</pico-muted>")
		}
	}
	v.summary = Format(strings.Join(parts, "  "+v.g.dot+"  "), false)
	parts = append(parts, "<pico-muted>"+FormatElapsed(v.now().Sub(v.start))+"</pico-muted>")
	// A block drawn past the view, such as update's bump, already ends with a blank line.
	v.io.mu.Lock()
	lead := "\n"
	if v.io.afterCard {
		lead = ""
	}
	v.io.mu.Unlock()
	v.write(lead + v.summaryLines(parts))
}

// Summary is the summary line Close printed, without the time, as plain text; "" when it printed none.
func (v *CommandView) Summary() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.summary
}

// summaryLines joins the summary's parts with dots, starting a new line between parts, never inside
// one, where the line would pass the terminal's width.
func (v *CommandView) summaryLines(parts []string) string {
	// One column stays free, as panelWidth leaves it.
	limit := v.io.Width - 1
	if v.io.Width <= 0 {
		limit = 1 << 30
	}
	sep := "  <pico-muted>" + v.g.dot + "</pico-muted>  "
	sepWidth := ansi.StringWidth(Format(sep, true))
	var b strings.Builder
	line, width := "", 0
	for _, part := range parts {
		w := ansi.StringWidth(Format(part, true))
		if line != "" && len(Indent)+width+sepWidth+w > limit {
			b.WriteString(Indent + line + "\n")
			line, width = "", 0
		}
		if line != "" {
			line += sep
			width += sepWidth
		}
		line += part
		width += w
	}
	b.WriteString(Indent + line + "\n")
	return b.String()
}

// solverProblems draws a failed resolution as one card: each problem in Pico's sentences, then the steps
// that may fix it.
func (v *CommandView) solverProblems(e Event) {
	v.failed = true
	v.commitPending()
	card := Card{Tone: ToneError, Title: "Pico can't find versions that work together", Try: e.Hints}
	for i, sentences := range e.Problems {
		if len(e.Problems) > 1 {
			if i > 0 {
				card.Body = append(card.Body, "")
			}
			card.Body = append(card.Body, "<pico-heading>Problem "+strconv.Itoa(i+1)+"</pico-heading>")
		}
		for _, sentence := range sentences {
			card.Body = append(card.Body, Escape("• "+sentence))
		}
	}
	v.drawCard(card)
}

// Step prints a done step, for a command that reports steps of its own around the ones it runs.
func (v *CommandView) Step(text string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.flush()
	v.step(text)
}

func (v *CommandView) step(text string) {
	v.commitPending()
	v.line("  <pico-success>" + v.g.ok + "</pico-success> " + Escape(text))
}

// commitPending prints a step that started earlier, as done, or as failed after an error.
func (v *CommandView) commitPending() {
	if v.pending == "" {
		return
	}
	text := v.pending
	v.pending = ""
	if v.failed {
		v.line("  <pico-danger>" + v.g.fail + "</pico-danger> " + Escape(text))
		return
	}
	v.line("  <pico-success>" + v.g.ok + "</pico-success> " + Escape(text))
}

// flush prints the pending step, the open heading and its rows, aligned, then the steps kept for after
// the list. Package rows that repeat the lock list collapse into one step.
func (v *CommandView) flush() {
	v.commitPending()
	v.flushRows()
	for _, step := range v.later {
		v.step(step)
	}
	v.later = nil
}

func (v *CommandView) flushRows() {
	rows := v.rows
	v.rows = nil
	if v.inPackages {
		if len(rows) == 0 {
			return
		}
		v.inPackages = false
		if sameChanges(rows, v.lockRows) && len(v.patched) == 0 {
			v.heading = ""
			v.step("Vendor folder updated")
			return
		}
	} else if v.heading != "" {
		v.lockRows = rows
	}
	nameWidth := 0
	for _, row := range rows {
		nameWidth = max(nameWidth, ansi.StringWidth(row.Name))
	}
	if v.heading == "" {
		for _, row := range rows {
			v.line(v.row(row, nameWidth))
		}
		return
	}
	inner := panelWidth(v.io.Width) - 4
	lines := make([]string, len(rows))
	for i, row := range rows {
		lines[i] = ansi.Truncate(Format(strings.TrimPrefix(v.row(row, nameWidth), "    "), true), inner, "…")
	}
	title := Format(v.heading, false)
	v.heading = ""
	v.emit("\n" + Panel(title, lines, 0, v.io.ASCII, true) + "\n\n")
}

// panelWidth is the widest a panel gets on a terminal width columns wide, or a common width when unknown.
func panelWidth(width int) int {
	if width <= 0 {
		width = 100
	}
	return width - len(Indent) - 1
}

// sameChanges reports whether the installed rows are the lock rows, apart from the lock's own wording.
func sameChanges(rows, lock []PackageRow) bool {
	key := func(r PackageRow) string {
		action := r.Action
		if action == ActionLock {
			action = ActionInstall
		}
		return action + " " + r.Name + " " + r.From + " " + r.To
	}
	a, b := make([]string, len(rows)), make([]string, len(lock))
	for i, r := range rows {
		a[i] = key(r)
	}
	for i, r := range lock {
		b[i] = key(r)
	}
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func (v *CommandView) row(row PackageRow, nameWidth int) string {
	symbol, style := v.g.install, "pico-success"
	switch row.Action {
	case ActionUpgrade:
		symbol, style = v.g.upgrade, "pico-name"
	case ActionDowngrade:
		symbol, style = v.g.downgrade, "pico-warning"
	case ActionRemove:
		symbol, style = v.g.remove, "pico-danger"
	case ActionAlias:
		symbol, style = v.g.alias, "pico-muted"
	case ActionReinstall:
		symbol, style = v.g.reinstall, "pico-name"
	}
	versions := Escape(row.To)
	if row.From != "" {
		versions = Escape(row.From) + " <pico-muted>" + v.g.arrow + "</pico-muted> " + Escape(row.To)
	}
	line := "    <" + style + ">" + symbol + "</" + style + "> <pico-name>" + Escape(row.Name) + "</pico-name>" +
		strings.Repeat(" ", nameWidth-ansi.StringWidth(row.Name)) + "  " + versions
	note := row.Note
	if v.patched[row.Name] && row.Action != ActionLock {
		note = strings.TrimPrefix(note+", patched", ", ")
	}
	if note != "" {
		line += "  <pico-muted>" + Escape(strings.ToLower(note[:1])+note[1:]) + "</pico-muted>"
	}
	return line
}

// counts lists the non-zero operation counts of e.
func (v *CommandView) counts(e Event) string {
	var parts []string
	for _, part := range []struct {
		n    int
		noun string
	}{{e.Installs, "install"}, {e.Updates, "update"}, {e.Removals, "removal"}} {
		if part.n > 0 {
			parts = append(parts, Count(part.n, part.noun))
		}
	}
	return "<pico-muted>" + strings.Join(parts, " "+v.g.dot+" ") + "</pico-muted>"
}

func (v *CommandView) summaryCounts() string {
	var parts []string
	for _, part := range []struct {
		n     int
		verb  string
		style string
	}{{v.installs, "installed", "pico-success"}, {v.updates, "updated", "pico-accent"}, {v.removals, "removed", "pico-danger"}} {
		if part.n > 0 {
			parts = append(parts, fmt.Sprintf("<%s>%d %s</%s>", part.style, part.n, part.verb, part.style))
		}
	}
	if len(parts) == 0 {
		return "<pico-success>Done</pico-success>"
	}
	return strings.Join(parts, "  <pico-muted>"+v.g.dot+"</pico-muted>  ")
}

func (v *CommandView) line(text string) {
	v.write(text + "\n")
}

// write prints tagged text.
func (v *CommandView) write(text string) {
	v.emit(Format(text, true))
}

// emit prints formatted text after the header, the first time, and the warnings waiting for a line.
func (v *CommandView) emit(formatted string) {
	if v.afterCard && formatted != "" && !strings.HasPrefix(formatted, "\n") {
		formatted = "\n" + formatted
	}
	v.afterCard = false
	if len(v.warnings) > 0 {
		cards := v.warnings
		v.warnings = nil
		v.drawCard(mergedWarnings(cards))
		v.emit(formatted)
		return
	}
	if !v.started {
		v.started = true
		v.io.mu.Lock()
		if !v.io.headed {
			formatted = Format("\n"+Header("pico", v.command, v.Detail)+"\n\n", true) + strings.TrimPrefix(formatted, "\n")
			// The run has its header, so a report drawn after the view, such as update's bump, adds none.
			v.io.headed = true
		} else if !v.io.afterCard && !strings.HasPrefix(formatted, "\n") {
			// A header printed before the view, such as global's, is followed by a blank line too.
			formatted = "\n" + formatted
		}
		v.io.mu.Unlock()
	}
	if v.onLine != nil {
		v.onLine(formatted)
	}
	v.print(formatted)
}

func (v *CommandView) print(formatted string) {
	v.io.mu.Lock()
	v.io.afterCard, v.io.headerLast = false, false
	if v.live != nil {
		v.io.mu.Unlock()
		v.live.println(formatted)
		return
	}
	defer v.io.mu.Unlock()
	write(v.io.Err, formatted)
}

// Count is "n noun", with an s unless n is one.
func Count(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}

// FormatElapsed prints milliseconds below a second and seconds with one decimal above.
func FormatElapsed(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%d ms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1f s", d.Seconds())
}
