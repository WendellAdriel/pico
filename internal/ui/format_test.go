package ui

import (
	"strings"
	"testing"
)

func TestFormatPlainStripsKnownTagsLikeSymfony(t *testing.T) {
	tests := map[string]string{
		"<info>install</info> done":            "install done",
		"<comment>--format</comment>":          "--format",
		"keep <packages>... as text":           "keep <packages>... as text",
		"<fg=red;options=bold>red</>":          "red",
		"<error>nested <info>tags</info></>":   "nested tags",
		`escaped \<info> tag`:                  "escaped <info> tag",
		"<warning>careful</warning>":           "careful",
		"a < b > c":                            "a < b > c",
		"<href=https://example.org>link</>":    "link",
		"<INFO>case matters for styles</INFO>": "<INFO>case matters for styles</INFO>",
	}
	for message, want := range tests {
		if got := Format(message, false); got != want {
			t.Errorf("Format(%q) = %q, want %q", message, got, want)
		}
	}
}

func TestFormatDecoratedColorsEveryLine(t *testing.T) {
	got := Format("<info>one\ntwo</info>", true)
	lines := strings.Split(got, "\n")
	if len(lines) != 2 {
		t.Fatalf("got %q, want two lines", got)
	}
	for _, line := range lines {
		if !strings.Contains(line, "\x1b[") {
			t.Errorf("line %q has no color", line)
		}
	}
	if stripped := StripANSI(got); stripped != "one\ntwo" {
		t.Errorf("text changed to %q", stripped)
	}
}

func TestEscapeKeepsTagsLiteral(t *testing.T) {
	if got := Format(Escape("<info>x</info>"), false); got != "<info>x</info>" {
		t.Errorf("escaped text came back as %q", got)
	}
	if got := Format(Escape(`C:\path\`), false); got != `C:\path\` {
		t.Errorf("trailing backslash came back as %q", got)
	}
}

func TestDecoratedOutputKeepsTabs(t *testing.T) {
	if got := StripANSI(Format("<error>a\tb</error>", true)); got != "a\tb" {
		t.Errorf("got %q", got)
	}
}
