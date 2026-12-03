package ui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// The picker searches what is typed and returns the result under the cursor; a stale search is dropped.
func TestPickReturnsTheChosenResult(t *testing.T) {
	io := &IO{}
	search := func(query string) (PickResults, error) {
		return PickResults{Items: []PickItem{{Name: query + "/a", Description: "first"}, {Name: query + "/b", Note: "abandoned", Warn: true}}, Total: 9}, nil
	}
	var m tea.Model = newPickModel(io, Question{Title: "Search for a package"}, search)
	m = typeText(m, "acme")
	m, _ = m.Update(pickResultMsg{query: "acm", results: PickResults{Items: []PickItem{{Name: "stale/x"}}}})
	if strings.Contains(m.View().Content, "stale/x") {
		t.Fatal("a result for an older query is shown")
	}
	m, cmd := m.Update(pickSearchMsg{query: "acme"})
	m, _ = m.Update(cmd())
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"› acme/a", "first", "acme/b", "abandoned", "2 of 9 matches"} {
		if !strings.Contains(view, want) {
			t.Errorf("want %q in:\n%s", want, view)
		}
	}
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := m.(pickModel); !got.done || got.picked != "acme/b" {
		t.Fatalf("done %v, picked %q", got.done, got.picked)
	}
	if view := ansi.Strip(m.View().Content); view != Indent+"✓ Search for a package  acme/b\n" {
		t.Errorf("final view %q", view)
	}
}

// An empty enter ends the picker with nothing picked, and a full name with no match is taken as typed.
func TestPickEndsOrTakesAFullName(t *testing.T) {
	none := func(string) (PickResults, error) { return PickResults{}, nil }
	var m tea.Model = newPickModel(&IO{}, Question{Title: "Search"}, none)
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := m.(pickModel); !got.done || got.picked != "" {
		t.Fatalf("empty enter: done %v, picked %q", got.done, got.picked)
	}
	m = newPickModel(&IO{}, Question{Title: "Search"}, none)
	m = typeText(m, "acme/private")
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := m.(pickModel); got.picked != "acme/private" {
		t.Fatalf("picked %q", got.picked)
	}
}

// The checkbox list toggles with space and a, and enter needs one checked choice.
func TestPickManyToggles(t *testing.T) {
	q := Question{Title: "Which packages should be updated?", Choices: []Choice{{Key: "acme/lib", Label: "acme/lib"}, {Key: "acme/log", Label: "acme/log"}}}
	var m tea.Model = manyModel{io: &IO{}, q: q, checked: map[int]bool{}, action: "update"}
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.(manyModel).done {
		t.Fatal("enter with nothing checked ended the prompt")
	}
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "› [x]  acme/log") || !strings.Contains(view, "enter update 1") {
		t.Fatalf("view:\n%s", view)
	}
	m, _ = m.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if view := ansi.Strip(m.View().Content); view != Indent+"✓ Which packages should be updated?  acme/lib, acme/log\n" {
		t.Errorf("final view %q", view)
	}
}

// A validated answer stays open with the error until it passes.
func TestInputModelValidates(t *testing.T) {
	m := newInputModel(&IO{}, Question{Title: "Package name"}, "user/app", false)
	m.validate = func(v string) (string, error) {
		if !strings.Contains(v, "/") {
			return "", errors.New("The package name " + v + " is invalid")
		}
		return v, nil
	}
	var model tea.Model = m
	model = typeText(model, "Bad")
	model, _ = model.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := model.(inputModel); got.done || !strings.Contains(ansi.Strip(got.View().Content), "The package name Bad is invalid") {
		t.Fatalf("done %v, view:\n%s", got.done, got.View().Content)
	}
	for range 3 {
		model, _ = model.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	model, _ = model.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := model.(inputModel); !got.done || got.result != "user/app" {
		t.Fatalf("done %v, result %q", got.done, got.result)
	}
}

// PickFrom lists every item, narrows them as the user types, and returns the one under the cursor.
func TestPickFromFiltersItsItems(t *testing.T) {
	items := []PickItem{{Name: "phpstan", Note: "vendor/bin"}, {Name: "pest", Note: "vendor/bin"}, {Name: "console", Note: "project bin"}}
	var model tea.Model = newPickModelWith(items)
	if view := ansi.Strip(model.View().Content); !strings.Contains(view, "esc cancel · 3 binaries") || !strings.Contains(view, "console") {
		t.Fatalf("view:\n%s", view)
	}
	model = typeText(model, "P")
	view := ansi.Strip(model.View().Content)
	if strings.Contains(view, "console") || !strings.Contains(view, "2 of 3 binaries") {
		t.Fatalf("filtered view:\n%s", view)
	}
	model, _ = model.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	model, _ = model.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := model.(pickModel); !got.done || got.picked != "pest" {
		t.Fatalf("done %v, picked %q", got.done, got.picked)
	}
	model = typeText(newPickModelWith(items), "zzz")
	model, _ = model.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := model.(pickModel); got.done {
		t.Fatal("enter with no match must not end the picker")
	}
}

// newPickModelWith is PickFrom's model before it runs.
func newPickModelWith(items []PickItem) pickModel {
	m := newPickModel(&IO{}, Question{Title: "Binary to run"}, nil)
	m.fixed, m.action, m.nouns = items, "run", [2]string{"binary", "binaries"}
	m.results = PickResults{Items: items, Total: len(items)}
	return m
}
