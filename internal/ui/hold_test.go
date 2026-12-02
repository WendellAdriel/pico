package ui

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestHeldWarningsPrintUnderTheOneHeader(t *testing.T) {
	var out bytes.Buffer
	o := &IO{Out: &out, Err: &out, OutDecorated: true, ErrDecorated: true, Verbosity: Normal, Width: 80}
	o.HoldWarnings()
	warning := Warning("<warning>acme/app has no version</warning>", "acme/app has no version", "Pico uses 1.0.0.")
	o.Notify(Normal, warning)
	o.Notify(Normal, warning)
	o.WriteHeader(Header("pico", "validate", "composer.json"))
	o.WriteHeader(Header("pico", "validate", "again"))
	got := ansi.Strip(out.String())
	if !strings.HasPrefix(strings.TrimLeft(got, "\n"), "  pico  validate  composer.json\n") {
		t.Errorf("the header must come first:\n%s", got)
	}
	if strings.Contains(got, "again") || strings.Count(got, "acme/app has no version") != 1 {
		t.Errorf("one header and one warning:\n%s", got)
	}
}

func TestPanelCutsLinesToItsWidth(t *testing.T) {
	panel := Panel("Scripts", []string{"greet  " + strings.Repeat("x", 60)}, 30, false, false)
	for _, line := range strings.Split(panel, "\n") {
		if w := ansi.StringWidth(line); w != len(Indent)+30 {
			t.Errorf("line is %d wide, want %d:\n%s", w, len(Indent)+30, panel)
		}
	}
	if !strings.Contains(panel, "…") {
		t.Errorf("a cut line ends with …:\n%s", panel)
	}
}

func TestCardKeepsAnOptionWholeWhenATryLineWraps(t *testing.T) {
	card := Card{Tone: ToneNote, Title: "Faster autoloading in production", Try: []string{"pico dump-autoload --optimize --no-dev"}}
	got := ansi.Strip(card.Render(40, false, false))
	if !strings.Contains(got, "--no-dev") {
		t.Errorf("--no-dev must stay on one line:\n%s", got)
	}
	for _, line := range strings.Split(got, "\n") {
		if ansi.StringWidth(line) > 40 {
			t.Errorf("line wider than 40:\n%s", got)
		}
	}
}

func TestMergedWarningsListEachTryOnce(t *testing.T) {
	merged := mergedWarnings([]Card{
		{Tone: ToneWarning, Title: "acme/tool matches nothing", Try: []string{"pico show"}},
		{Tone: ToneWarning, Title: "Nothing to reinstall", Try: []string{"pico show"}},
	})
	if len(merged.Try) != 1 {
		t.Errorf("Try = %q, want pico show once", merged.Try)
	}
}

func TestFlushHeaderKeepsWarningsHeldWithoutAPendingHeader(t *testing.T) {
	var out bytes.Buffer
	o := &IO{Out: &out, Err: &out, OutDecorated: true, ErrDecorated: true, Verbosity: Normal, Width: 80}
	o.HoldWarnings()
	o.Notify(Normal, Warning("<warning>acme/app has no version</warning>", "acme/app has no version"))
	o.FlushHeader()
	if out.Len() != 0 {
		t.Errorf("the warning must wait for the header:\n%s", out.String())
	}
	o.PendHeader(Header("pico", "greet", ""))
	o.FlushHeader()
	if got := ansi.Strip(out.String()); !strings.HasPrefix(got, "\n  pico  greet\n") || !strings.Contains(got, "acme/app has no version") {
		t.Errorf("a pending header prints first, then the warning:\n%s", got)
	}
}
