package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func typeText(m tea.Model, text string) tea.Model {
	for _, r := range text {
		m, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return m
}

func TestPromptModelReturnsTheTypedAnswer(t *testing.T) {
	var m tea.Model = newPromptModel("Continue? ", false)
	m = typeText(m, "yes")
	m, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	result := m.(promptModel)
	if !result.done || result.input.Value() != "yes" || cmd == nil {
		t.Fatalf("done %v, value %q, quit %v", result.done, result.input.Value(), cmd != nil)
	}
	if view := m.View().Content; view != "Continue? yes\n" {
		t.Errorf("final view %q stays in scrollback, want the question and answer", view)
	}
}

func TestPromptWrapsAQuestionWiderThanTheTerminal(t *testing.T) {
	var m tea.Model = newPromptModel("Use the composer.json in /a/very/long/project/path? (Y/n) ", false)
	m, _ = m.Update(tea.WindowSizeMsg{Width: 30, Height: 10})
	m = typeText(m, "y")
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	view := m.View().Content
	for line := range strings.SplitSeq(strings.TrimSuffix(view, "\n"), "\n") {
		if len(line) > 30 {
			t.Errorf("line %q is wider than the terminal", line)
		}
	}
	if !strings.Contains(view, "(Y/n)") || !strings.HasSuffix(view, "y\n") {
		t.Errorf("view %q lost part of the question or the answer", view)
	}
}

func TestSecretPromptNeverShowsTheAnswer(t *testing.T) {
	var m tea.Model = newPromptModel("Token: ", true)
	m = typeText(m, "s3cret")
	if strings.Contains(m.View().Content, "s3cret") {
		t.Fatal("the secret is visible while typing")
	}
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if view := m.View().Content; strings.Contains(view, "s3cret") {
		t.Fatalf("the secret stays visible after the prompt: %q", view)
	}
	if m.(promptModel).input.Value() != "s3cret" {
		t.Fatal("the secret was not captured")
	}
}

func TestCtrlCAndEscCancelAPrompt(t *testing.T) {
	for _, key := range []tea.KeyPressMsg{{Code: 'c', Mod: tea.ModCtrl}, {Code: tea.KeyEscape}} {
		var m tea.Model = newPromptModel("Name: ", false)
		m = typeText(m, "half")
		m, _ = m.Update(key)
		if !m.(promptModel).canceled {
			t.Errorf("%s did not cancel the prompt", key)
		}
	}
}

func TestPromptsWithoutInteractionUseDefaults(t *testing.T) {
	o := &IO{Interactive: false}
	ctx := context.Background()
	if ok, err := o.Confirm(ctx, Question{Composer: "Run? "}, true); err != nil || !ok {
		t.Errorf("confirm gave %v, %v", ok, err)
	}
	if answer, err := o.Ask(ctx, Question{Composer: "Name? "}, "pico"); err != nil || answer != "pico" {
		t.Errorf("ask gave %q, %v", answer, err)
	}
	if answer, err := o.AskSecret(ctx, Question{Composer: "Token? "}); err != nil || answer != "" {
		t.Errorf("secret gave %q, %v", answer, err)
	}
}

func TestConfirmedFollowsSymfony(t *testing.T) {
	tests := []struct {
		answer   string
		fallback bool
		want     bool
	}{
		{"", true, true}, {"", false, false}, {"y", false, true}, {"Yes", false, true},
		{"n", true, false}, {"maybe", true, false}, {"maybe", false, false},
	}
	for _, test := range tests {
		if got := confirmed(test.answer, test.fallback); got != test.want {
			t.Errorf("confirmed(%q, %v) = %v", test.answer, test.fallback, got)
		}
	}
}

func TestPromptsWithoutATerminalReadALine(t *testing.T) {
	var stderr strings.Builder
	o := &IO{Interactive: true, In: strings.NewReader("y\nrest"), Err: &stderr}
	ok, err := o.Confirm(context.Background(), Question{Composer: "Run? "}, false)
	if err != nil || !ok || stderr.String() != "Run? " {
		t.Fatalf("confirm gave %v, %v, stderr %q", ok, err, stderr.String())
	}
	if _, err := (&IO{Interactive: true, In: strings.NewReader(""), Err: &stderr}).Ask(context.Background(), Question{Composer: "Name? "}, "x"); !errors.Is(err, ErrAborted) {
		t.Errorf("EOF gave %v, want ErrAborted", err)
	}
}
