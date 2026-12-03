package ui

import (
	"context"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// PickItem is one search result in Pick. Description and Note are plain text; Note sits in the last
// column, such as a download count, and Warn colors it as a warning, such as "abandoned".
type PickItem struct {
	Name, Description, Note string
	Warn                    bool
}

// PickResults are the results of one search, of Total matches in all.
type PickResults struct {
	Items []PickItem
	Total int
}

// pickShown is how many results Pick lists at once.
const pickShown = 8

// pickDelay waits for typing to pause before a search starts.
const pickDelay = 150 * time.Millisecond

// Pick asks for a package with a live search, for Pico's design only. It returns the name picked, "" for
// an empty enter or Esc, and ErrCanceled for Ctrl-C.
func (o *IO) Pick(ctx context.Context, q Question, search func(query string) (PickResults, error)) (string, error) {
	defer o.blockedOn(q.Title, KindQuestion)()
	final, err := o.runPrompt(ctx, newPickModel(o, q, search))
	if err != nil {
		return "", err
	}
	m := final.(pickModel)
	if m.canceled {
		return "", ErrCanceled
	}
	return m.picked, m.err
}

// PicksLive reports whether questions draw in Pico's design, where Pick and PickMany work.
func (o *IO) PicksLive() bool {
	return o.Interactive && o.Terminal && o.DrawsCards()
}

type pickResultMsg struct {
	query   string
	results PickResults
	err     error
}

type pickSearchMsg struct{ query string }

type pickModel struct {
	io       *IO
	q        Question
	input    textinput.Model
	search   func(string) (PickResults, error)
	results  PickResults
	query    string // the query the results answer
	cursor   int
	picked   string
	err      error
	done     bool
	canceled bool
	width    int
}

func newPickModel(o *IO, q Question, search func(string) (PickResults, error)) pickModel {
	_, _, pointer := o.marks()
	input := textinput.New()
	input.Prompt = Format("<pico-accent>"+pointer+"</pico-accent> ", o.ErrDecorated)
	input.Focus()
	return pickModel{io: o, q: q, input: input, search: search}
}

func (m pickModel) Init() tea.Cmd { return nil }

func (m pickModel) runSearch(query string) tea.Cmd {
	return func() tea.Msg {
		results, err := m.search(query)
		return pickResultMsg{query: query, results: results, err: err}
	}
}

func (m pickModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		return m, nil
	case pickSearchMsg:
		if msg.query != strings.TrimSpace(m.input.Value()) || msg.query == "" {
			return m, nil
		}
		return m, m.runSearch(msg.query)
	case pickResultMsg:
		if msg.query != strings.TrimSpace(m.input.Value()) {
			return m, nil
		}
		if msg.err != nil {
			m.err = msg.err
			m.done = true
			return m, tea.Quit
		}
		m.results, m.query, m.cursor = msg.results, msg.query, 0
		return m, nil
	case tea.KeyPressMsg:
		switch msg.String() {
		case "up", "shift+tab":
			if n := len(m.shown()); n > 0 {
				m.cursor = (m.cursor + n - 1) % n
			}
			return m, nil
		case "down", "tab":
			if n := len(m.shown()); n > 0 {
				m.cursor = (m.cursor + 1) % n
			}
			return m, nil
		case "enter":
			query := strings.TrimSpace(m.input.Value())
			switch {
			case query == "":
			case m.query == query && len(m.results.Items) > 0:
				m.picked = m.shown()[m.cursor].Name
			case strings.Contains(query, "/"):
				// A full name not listed, as Composer's prompt takes one.
				m.picked = query
			default:
				return m, nil
			}
			m.done = true
			return m, tea.Quit
		case "esc":
			m.done = true
			return m, tea.Quit
		case "ctrl+c":
			m.canceled = true
			return m, tea.Quit
		}
	}
	before := m.input.Value()
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	if query := strings.TrimSpace(m.input.Value()); m.input.Value() != before {
		if query == "" {
			m.results, m.query = PickResults{}, ""
		}
		next := tea.Tick(pickDelay, func(time.Time) tea.Msg { return pickSearchMsg{query: query} })
		return m, tea.Batch(cmd, next)
	}
	return m, cmd
}

func (m pickModel) shown() []PickItem {
	return m.results.Items[:min(len(m.results.Items), pickShown)]
}

func (m pickModel) View() tea.View {
	ok, canceled, pointer := m.io.marks()
	if m.canceled {
		return tea.NewView(m.render(Indent+"<pico-danger>"+canceled+"</pico-danger> "+m.q.Title+"  <pico-muted>canceled</pico-muted>") + "\n")
	}
	if m.done {
		answer := "<pico-muted>done</pico-muted>"
		if m.picked != "" {
			answer = "<pico-accent>" + Escape(m.picked) + "</pico-accent>"
		}
		return tea.NewView(m.render(Indent+"<pico-success>"+ok+"</pico-success> "+m.q.Title+"  "+answer) + "\n")
	}
	head := m.render(strings.Join(questionHead(m.q, false), "\n")) + "\n" + Indent + "  " + m.input.View()
	lines := []string{""}
	items := m.shown()
	nameWidth, descWidth := 0, 0
	for _, item := range items {
		nameWidth = max(nameWidth, ansi.StringWidth(item.Name))
	}
	width := m.width
	if width <= 0 {
		width = 100
	}
	// The description takes what the name, the note and the frame leave, up to 45 columns.
	descWidth = min(45, max(0, width-len(Indent)-4-nameWidth-2-2-12))
	for i, item := range items {
		desc := ansi.Truncate(item.Description, descWidth, "…")
		pad := strings.Repeat(" ", nameWidth-ansi.StringWidth(item.Name))
		line := "    " + Escape(item.Name) + pad
		if i == m.cursor {
			line = "  <pico-accent>" + pointer + " " + Escape(item.Name) + "</pico-accent>" + pad
		}
		if descWidth > 0 {
			line += "  <pico-muted>" + Escape(desc) + strings.Repeat(" ", descWidth-ansi.StringWidth(desc)) + "</pico-muted>"
		}
		if item.Note != "" {
			style := "pico-muted"
			if item.Warn {
				style = "pico-warning"
			}
			line += "  <" + style + ">" + Escape(item.Note) + "</" + style + ">"
		}
		lines = append(lines, Indent+line)
	}
	query := strings.TrimSpace(m.input.Value())
	switch {
	case query == "":
	case m.query != query:
		lines = append(lines, Indent+"    <pico-muted>searching…</pico-muted>")
	case len(items) == 0:
		lines = append(lines, Indent+"    <pico-muted>no matches · enter adds a full vendor/name as typed</pico-muted>")
	}
	keys := "↑↓ move · enter add · esc done"
	if m.io.ASCII {
		keys = "up/down move - enter add - esc done"
	}
	if m.query == query && query != "" {
		keys += " · " + strconv.Itoa(len(items)) + " of " + strconv.Itoa(max(m.results.Total, len(items))) + " matches"
	}
	lines = append(lines, "", Indent+"  <pico-muted>"+keys+"</pico-muted>")
	return tea.NewView(head + "\n" + m.render(strings.Join(lines, "\n")))
}

func (m pickModel) render(markup string) string {
	return wrapView(Format(markup, m.io.ErrDecorated), m.width)
}

// PickMany asks for any number of choices as checkboxes, starting with selected checked; action names what
// enter does. It returns the checked keys in order, and ErrCanceled on Esc or Ctrl-C.
func (o *IO) PickMany(ctx context.Context, q Question, selected []string, action string) ([]string, error) {
	defer o.blockedOn(q.Title, KindQuestion)()
	m := manyModel{io: o, q: q, checked: map[int]bool{}, action: action}
	for i, choice := range q.Choices {
		for _, key := range selected {
			if key == choice.Key {
				m.checked[i] = true
			}
		}
	}
	final, err := o.runPrompt(ctx, m)
	if err != nil {
		return nil, err
	}
	m = final.(manyModel)
	if m.canceled {
		return nil, ErrCanceled
	}
	var keys []string
	for i, choice := range q.Choices {
		if m.checked[i] {
			keys = append(keys, choice.Key)
		}
	}
	return keys, nil
}

type manyModel struct {
	io       *IO
	q        Question
	checked  map[int]bool
	action   string
	cursor   int
	done     bool
	canceled bool
	width    int
}

func (m manyModel) Init() tea.Cmd { return nil }

func (m manyModel) count() int {
	n := 0
	for _, on := range m.checked {
		if on {
			n++
		}
	}
	return n
}

func (m manyModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
	case tea.KeyPressMsg:
		n := len(m.q.Choices)
		switch msg.String() {
		case "up", "k", "shift+tab":
			m.cursor = (m.cursor + n - 1) % n
		case "down", "j", "tab":
			m.cursor = (m.cursor + 1) % n
		case "space", "x":
			m.checked[m.cursor] = !m.checked[m.cursor]
		case "a":
			all := m.count() < n
			for i := range m.q.Choices {
				m.checked[i] = all
			}
		case "enter":
			if m.count() > 0 {
				m.done = true
				return m, tea.Quit
			}
		case "esc", "ctrl+c":
			m.canceled = true
			return m, tea.Quit
		}
	}
	return m, nil
}

func (m manyModel) View() tea.View {
	ok, canceled, pointer := m.io.marks()
	if m.canceled {
		return tea.NewView(m.render(Indent+"<pico-danger>"+canceled+"</pico-danger> "+m.q.Title+"  <pico-muted>canceled</pico-muted>") + "\n")
	}
	if m.done {
		var names []string
		for i, choice := range m.q.Choices {
			if m.checked[i] {
				names = append(names, choice.Label)
			}
		}
		return tea.NewView(m.render(Indent+"<pico-success>"+ok+"</pico-success> "+m.q.Title+"  <pico-accent>"+strings.Join(names, ", ")+"</pico-accent>") + "\n")
	}
	lines := questionHead(m.q, true)
	labelWidth := 0
	for _, choice := range m.q.Choices {
		labelWidth = max(labelWidth, ansi.StringWidth(Format(choice.Label, false)))
	}
	for i, choice := range m.q.Choices {
		box := "[ ]"
		if m.checked[i] {
			box = "<pico-success>[x]</pico-success>"
		}
		pad := strings.Repeat(" ", labelWidth-ansi.StringWidth(Format(choice.Label, false)))
		lead := "    "
		label := choice.Label
		if i == m.cursor {
			lead = "  <pico-accent>" + pointer + "</pico-accent> "
			label = "<pico-accent>" + label + "</pico-accent>"
		}
		line := Indent + lead + box + "  " + label + pad
		if choice.Note != "" {
			line += "  " + choice.Note
		}
		lines = append(lines, line)
	}
	keys := "↑↓ move · space toggle · a all · "
	if m.io.ASCII {
		keys = "up/down move - space toggle - a all - "
	}
	keys += "enter " + m.action + " " + strconv.Itoa(m.count()) + " · esc cancel"
	lines = append(lines, "", Indent+"  <pico-muted>"+keys+"</pico-muted>")
	return tea.NewView(m.render(strings.Join(lines, "\n")))
}

func (m manyModel) render(markup string) string {
	return wrapView(Format(markup, m.io.ErrDecorated), m.width)
}

func (m pickModel) settled() bool { return m.done || m.canceled }
func (m manyModel) settled() bool { return m.done || m.canceled }
