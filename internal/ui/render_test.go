package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

func newTestView(ascii bool) (*IO, *CommandView, *strings.Builder) {
	var err strings.Builder
	o := &IO{Err: &err, ErrDecorated: true, Verbosity: Normal, ASCII: ascii, Width: 80}
	view := NewCommandView(o, "install")
	view.now = func() time.Time { return view.start.Add(42 * time.Millisecond) }
	o.View = view
	return o, view, &err
}

func lockInstall(o *IO) {
	o.Emit(Event{Kind: EventInstallingFromLock, Text: "<info>Installing dependencies from lock file</info>"})
	o.Emit(Event{Kind: EventPlatformChecked, Text: "<info>Verifying lock file contents can be installed on current platform.</info>"})
	o.Emit(Event{Kind: EventPackageOperations, Installs: 1, Updates: 1})
	o.Emit(Event{Kind: EventPackageOperation, Row: PackageRow{Action: ActionInstall, Name: "acme/lib", To: "1.1.0", Note: "Extracting archive"}})
	o.Emit(Event{Kind: EventPackageOperation, Row: PackageRow{Action: ActionUpgrade, Name: "acme/dependency", From: "1.0.0", To: "2.0.0"}})
	o.Emit(Event{Kind: EventAutoload, Text: "<info>Generating autoload files</info>"})
}

func TestCommandViewDrawsAnInstall(t *testing.T) {
	o, view, err := newTestView(false)
	lockInstall(o)
	view.Close(false)
	want := `
  pico  install

  ✓ Lock file fits this platform

  ╭─ Changes · 1 install · 1 update ─────────────╮
  │ + acme/lib         1.1.0  extracting archive │
  │ ↑ acme/dependency  1.0.0 → 2.0.0             │
  ╰──────────────────────────────────────────────╯

  ✓ Autoloader generated

  1 installed  ·  1 updated  ·  42 ms
`
	if got := ansi.Strip(err.String()); got != want {
		t.Errorf("view:\n%s\nwant:\n%s", got, want)
	}
}

// A source install's Composer line, started inline, is a detail: hidden at normal verbosity, muted at -v.
func TestCommandViewKeepsInlineOperationLinesForVerbose(t *testing.T) {
	for verbosity, want := range map[Verbosity]string{Normal: "", Verbose: "- Installing acme/lib (1.0.0): Cloning 1a2b3c"} {
		o, view, err := newTestView(false)
		o.Verbosity = verbosity
		o.WriteErrorInline("  - Installing <info>acme/lib</info> (<comment>1.0.0</comment>): ")
		o.WriteErrorAt(Debug, "    Cloning to cache")
		o.WriteErrorAt(Normal, "Cloning 1a2b3c")
		view.Close(false)
		got := ansi.Strip(err.String())
		if want == "" && strings.Contains(got, "Installing") || want != "" && !strings.Contains(got, want) {
			t.Errorf("verbosity %d:\n%s", verbosity, got)
		}
	}
}

func TestCommandViewFallsBackToASCII(t *testing.T) {
	o, view, err := newTestView(true)
	lockInstall(o)
	view.Close(false)
	got := ansi.Strip(err.String())
	for _, glyph := range []string{"✓", "↑", "→", "·"} {
		if strings.Contains(got, glyph) {
			t.Errorf("ASCII view printed %q:\n%s", glyph, got)
		}
	}
	if !strings.Contains(got, "ok Lock file fits this platform") || !strings.Contains(got, "^ acme/dependency  1.0.0 -> 2.0.0") {
		t.Errorf("ASCII view:\n%s", got)
	}
}

func TestCommandViewCollapsesInstallsThatRepeatTheLock(t *testing.T) {
	o, view, err := newTestView(false)
	row := PackageRow{Name: "acme/lib", From: "1.1.0", To: "2.0.0", Action: ActionUpgrade}
	o.Emit(Event{Kind: EventLockOperations, Updates: 1})
	o.Emit(Event{Kind: EventLockOperation, Row: row})
	o.Emit(Event{Kind: EventLockWritten})
	o.Emit(Event{Kind: EventPackageOperations, Updates: 1})
	row.Note = "Extracting archive"
	o.Emit(Event{Kind: EventPackageOperation, Row: row})
	o.Emit(Event{Kind: EventAutoload})
	view.Close(false)
	got := ansi.Strip(err.String())
	if strings.Count(got, "acme/lib") != 1 || !strings.Contains(got, "✓ Vendor folder updated") {
		t.Errorf("an install repeating the lock list must collapse into one step:\n%s", got)
	}
}

func TestCommandViewMarksTheStepThatFailed(t *testing.T) {
	o, view, err := newTestView(false)
	o.Emit(Event{Kind: EventPlatformChecked})
	o.WriteErrorAt(Quiet, "<error>Your lock file cannot be installed on this system without changes.</error>")
	view.Close(true)
	got := ansi.Strip(err.String())
	if !strings.Contains(got, "✗ Lock file fits this platform") || !strings.Contains(got, "╭─ ✗ Error") || !strings.Contains(got, "│ Your lock file cannot be installed on this system without changes. │") {
		t.Errorf("failed step:\n%s", got)
	}
	if strings.Contains(got, "42 ms") {
		t.Errorf("a failed command must not print a summary:\n%s", got)
	}
}

func TestEmitPrintsComposersLineWithoutAView(t *testing.T) {
	var out, err strings.Builder
	o := &IO{Out: &out, Err: &err, Verbosity: Normal}
	o.Emit(Event{Kind: EventLockWritten, Text: "<info>Writing lock file</info>"})
	o.Emit(Event{Kind: EventPatching, Text: "  - Patching <info>acme/lib</info>", Stdout: true})
	o.Emit(Event{Kind: EventPatched})
	o.Emit(Event{Kind: EventAutoload, Text: "detail", Verbosity: Verbose})
	if err.String() != "Writing lock file\n" || out.String() != "  - Patching acme/lib\n" {
		t.Errorf("stderr %q, stdout %q", err.String(), out.String())
	}
}

func TestCommandViewReplaysARecordedNoOp(t *testing.T) {
	o, view, err := newTestView(false)
	var recorded strings.Builder
	stop := view.RecordLines(func(text string) { recorded.WriteString(text) })
	o.Emit(Event{Kind: EventNothingToInstall})
	o.Emit(Event{Kind: EventAutoload})
	stop()
	view.Close(false)

	_, replay, err2 := newTestView(false)
	replay.Replay(recorded.String())
	replay.Close(false)
	if ansi.Strip(err2.String()) != ansi.Strip(err.String()) {
		t.Errorf("replay:\n%s\nwant:\n%s", ansi.Strip(err2.String()), ansi.Strip(err.String()))
	}
}

func TestCommandViewCountsPackagesFromTheStore(t *testing.T) {
	o, view, err := newTestView(false)
	o.Emit(Event{Kind: EventFetched, Row: PackageRow{Name: "acme/lib"}, FromStore: true})
	o.Emit(Event{Kind: EventFetched, Row: PackageRow{Name: "acme/dependency"}})
	lockInstall(o)
	view.Close(false)
	if got := ansi.Strip(err.String()); !strings.HasSuffix(got, "\n  1 installed  ·  1 updated  ·  1 from the store  ·  1 downloaded  ·  42 ms\n") {
		t.Errorf("summary:\n%s", got)
	}
}

// A prefetch installs nothing, so its summary counts packages fetched, and a narrow terminal breaks the
// line between its parts.
func TestCommandViewSummarizesAPrefetch(t *testing.T) {
	for _, c := range []struct {
		width int
		want  string
	}{
		{80, "\n  ✓ 2 packages prefetched  ·  1 downloaded  ·  1 already in the store  ·  42 ms\n"},
		{44, "\n  ✓ 2 packages prefetched  ·  1 downloaded\n  1 already in the store  ·  42 ms\n"},
		{0, "\n  ✓ 2 packages prefetched  ·  1 downloaded  ·  1 already in the store  ·  42 ms\n"},
	} {
		o, view, err := newTestView(false)
		o.Width = c.width
		o.Emit(Event{Kind: EventFetched, Row: PackageRow{Name: "acme/lib"}, FromStore: true})
		o.Emit(Event{Kind: EventFetched, Row: PackageRow{Name: "acme/dependency"}})
		o.Emit(Event{Kind: EventInstallingFromLock, Text: "<info>Installing dependencies from lock file</info>"})
		o.Emit(Event{Kind: EventPlatformChecked, Text: "<info>Verifying lock file contents can be installed on current platform.</info>"})
		o.Emit(Event{Kind: EventPackageOperations, Installs: 2, DownloadOnly: true})
		view.Close(false)
		if got := ansi.Strip(err.String()); !strings.HasSuffix(got, c.want) {
			t.Errorf("width %d:\n%s", c.width, got)
		}
	}
}

func TestCommandViewDrawsSolverProblemsWithWhatToDo(t *testing.T) {
	o, view, err := newTestView(false)
	o.Emit(Event{Kind: EventResolving})
	o.Emit(Event{
		Kind:      EventSolverProblems,
		Verbosity: Quiet,
		Text:      "<error>Your requirements could not be resolved to an installable set of packages.</error>",
		Problems: [][]string{
			{"composer.json requires acme/lib ^2.0, which acme/lib[2.0.0] fits.", "acme/lib 2.0.0 needs acme/dep ^1.1, but acme/dep[1.1.0] doesn't fit composer.json's 1.0.0."},
			{"composer.json requires acme/gone ^1.0, but no repository has it."},
		},
		Hints: []string{"<pico-muted>Run the command again with</pico-muted> -W <pico-muted>to let locked packages change too.</pico-muted>"},
	})
	view.Close(true)
	want := `
  pico  install

  ╭─ ✗ Pico can't find versions that work together ───────────────────────╮
  │ Problem 1                                                             │
  │ • composer.json requires acme/lib ^2.0, which acme/lib[2.0.0] fits.   │
  │ • acme/lib 2.0.0 needs acme/dep ^1.1, but acme/dep[1.1.0] doesn't fit │
  │   composer.json's 1.0.0.                                              │
  │                                                                       │
  │ Problem 2                                                             │
  │ • composer.json requires acme/gone ^1.0, but no repository has it.    │
  │                                                                       │
  │ Try                                                                   │
  │ › Run the command again with -W to let locked packages change too.    │
  ╰───────────────────────────────────────────────────────────────────────╯

`
	if got := ansi.Strip(err.String()); got != want {
		t.Errorf("view:\n%s\nwant:\n%s", got, want)
	}
}

func TestEmitPrintsSolverProblemsAsComposerDoes(t *testing.T) {
	var err strings.Builder
	o := &IO{Err: &err, Verbosity: Normal}
	e := Event{Kind: EventSolverProblems, Verbosity: Quiet, Text: "<error>Your requirements could not be resolved to an installable set of packages.</error>", Detail: "\n  Problem 1\n    - one\n"}
	o.Emit(e)
	if want := "Your requirements could not be resolved to an installable set of packages.\n\n  Problem 1\n    - one\n\n"; err.String() != want {
		t.Errorf("got %q, want %q", err.String(), want)
	}
	err.Reset()
	o.Verbosity = Quiet
	o.Emit(e)
	if want := "Your requirements could not be resolved to an installable set of packages.\n"; err.String() != want {
		t.Errorf("quiet: got %q, want %q", err.String(), want)
	}
}

// An update that removes and installs a package again keeps the update's counts in its summary.
func TestCommandViewSummaryCountsAnUpdateWithAReinstall(t *testing.T) {
	o, view, err := newTestView(false)
	o.Emit(Event{Kind: EventPackageOperations, Installs: 1, Updates: 1, Removals: 1})
	o.Emit(Event{Kind: EventPackageOperation, Row: PackageRow{Action: ActionRemove, Name: "acme/plugin", From: "1.0.0"}})
	o.Emit(Event{Kind: EventPackageOperation, Row: PackageRow{Action: ActionInstall, Name: "acme/plugin", To: "1.0.0"}})
	o.Emit(Event{Kind: EventPackageOperation, Row: PackageRow{Action: ActionUpgrade, Name: "acme/lib", From: "1.0.0", To: "2.0.0"}})
	view.Close(false)
	if got := ansi.Strip(err.String()); !strings.Contains(got, "1 installed  ·  1 updated  ·  1 removed  ·  42 ms") {
		t.Errorf("summary:\n%s", got)
	}
}
