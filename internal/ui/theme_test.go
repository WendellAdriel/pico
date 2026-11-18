package ui

import "testing"

func TestBoxFramesAndWrapsPlainText(t *testing.T) {
	got := Format(Box("Error", []string{"a <b> c", "one two three four five"}, 16, false), false)
	want := "╭─ Error ────╮\n" +
		"│ a <b> c    │\n" +
		"│ one two    │\n" +
		"│ three four │\n" +
		"│ five       │\n" +
		"╰────────────╯"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got := Format(Box("E", []string{"x"}, 20, true), false); got != "+- E --+\n| x    |\n+------+" {
		t.Errorf("ascii box:\n%s", got)
	}
}

func TestPicoTagsLeaveCommandTextAlone(t *testing.T) {
	// Composer usages contain words such as <name> and <title>, which must print as they are.
	text := "policy <action> [<name> [<arg1>]] <title> <heading> <muted>"
	if got := Format(text, false); got != text {
		t.Errorf("got %q", got)
	}
}

func TestPanelPadsRenderedLines(t *testing.T) {
	got := Panel("Inspect", []string{"show  info", "outdated"}, 18, false, false)
	want := "  ╭─ Inspect ──────╮\n" +
		"  │ show  info     │\n" +
		"  │ outdated       │\n" +
		"  ╰────────────────╯"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}
