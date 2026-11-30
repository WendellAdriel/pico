package ui

import (
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Question is a prompt in both designs: Composer's text for pipes, CI and --no-ansi, and Pico's for a color
// terminal. Title, Body and the choices' labels and notes are markup, so dynamic values go through Escape.
type Question struct {
	// Lead is a line Composer prints before the question, which Pico's title and body replace.
	Lead string
	// Composer is the question as Composer prints it, answered on the same line.
	Composer string
	// Title asks the question in Pico's words. Without it, the color terminal shows Composer's text too.
	Title string
	// Body says what the answer changes, under the title.
	Body string
	// Choices are the answers a select offers. Confirm offers yes and no when it has none.
	Choices []Choice
	// Initial is the key the select starts on, for a question whose default is Composer's help answer.
	Initial string
}

// Choice is one answer of a select. Key is the answer Composer's prompt takes, which also picks the
// choice from the keyboard.
type Choice struct {
	Key, Label, Note string
}

// picoPrompt reports whether a question draws in Pico's design.
func (o *IO) picoPrompt(q Question) bool {
	return q.Title != "" && o.Terminal && o.DrawsCards()
}

func (o *IO) marks() (ok, canceled, pointer string) {
	if o.ASCII {
		return "ok", "x", ">"
	}
	return "✓", "✗", "›"
}

// selectModel is a Pico question answered by moving through its choices or pressing a choice's key.
type selectModel struct {
	io       *IO
	q        Question
	cursor   int
	done     bool
	canceled bool
	width    int
}

func newSelectModel(o *IO, q Question, fallback string) selectModel {
	m := selectModel{io: o, q: q}
	if q.Initial != "" {
		fallback = q.Initial
	}
	for i, choice := range q.Choices {
		if choice.Key == fallback {
			m.cursor = i
		}
	}
	return m
}

func (m selectModel) Init() tea.Cmd { return nil }

func (m selectModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
	case tea.KeyPressMsg:
		switch key := msg.String(); key {
		case "up", "k", "shift+tab":
			m.cursor = (m.cursor + len(m.q.Choices) - 1) % len(m.q.Choices)
		case "down", "j", "tab":
			m.cursor = (m.cursor + 1) % len(m.q.Choices)
		case "enter", "space":
			m.done = true
			return m, tea.Quit
		case "ctrl+c", "esc":
			m.canceled = true
			return m, tea.Quit
		default:
			for i, choice := range m.q.Choices {
				if strings.EqualFold(key, choice.Key) {
					m.cursor, m.done = i, true
					return m, tea.Quit
				}
			}
		}
	}
	return m, nil
}

func (m selectModel) View() tea.View {
	ok, canceled, pointer := m.io.marks()
	if m.done {
		return tea.NewView(m.render(Indent+"<pico-success>"+ok+"</pico-success> "+m.q.Title+"  <pico-accent>"+m.q.Choices[m.cursor].Label+"</pico-accent>") + "\n")
	}
	if m.canceled {
		return tea.NewView(m.render(Indent+"<pico-danger>"+canceled+"</pico-danger> "+m.q.Title+"  <pico-muted>canceled</pico-muted>") + "\n")
	}
	lines := questionHead(m.q, true)
	labelWidth := 0
	for _, choice := range m.q.Choices {
		labelWidth = max(labelWidth, ansi.StringWidth(Format(choice.Label, false)))
	}
	keys := make([]string, 0, len(m.q.Choices))
	for i, choice := range m.q.Choices {
		pad := strings.Repeat(" ", labelWidth-ansi.StringWidth(Format(choice.Label, false)))
		line := Indent + "    " + choice.Label + pad
		if i == m.cursor {
			line = Indent + "  <pico-accent>" + pointer + " " + choice.Label + "</pico-accent>" + pad
		}
		if choice.Note != "" {
			line += "  <pico-muted>" + choice.Note + "</pico-muted>"
		}
		lines = append(lines, line)
		keys = append(keys, Escape(choice.Key))
	}
	move := "↑↓ move · enter choose · "
	if m.io.ASCII {
		move = "up/down move - enter choose - "
	}
	lines = append(lines, "", Indent+"  <pico-muted>"+move+strings.Join(keys, " ")+"</pico-muted>")
	return tea.NewView(m.render(strings.Join(lines, "\n")))
}

// questionHead is the title and body every Pico prompt starts with, and a blank line before a select's
// choices when gap is set.
func questionHead(q Question, gap bool) []string {
	lines := []string{Indent + "<pico-accent>?</pico-accent> " + q.Title}
	if q.Body != "" {
		for line := range strings.SplitSeq(q.Body, "\n") {
			lines = append(lines, Indent+"  <pico-muted>"+line+"</pico-muted>")
		}
	}
	if gap {
		lines = append(lines, "")
	}
	return lines
}

func (m selectModel) render(markup string) string {
	return wrapView(Format(markup, m.io.ErrDecorated), m.width)
}

// wrapView wraps a view at the terminal width, since the inline renderer cuts longer lines.
func wrapView(text string, width int) string {
	if width <= 0 {
		return text
	}
	return ansi.Wrap(text, width, "")
}

// inputModel is a Pico question answered with a line of text.
type inputModel struct {
	io       *IO
	q        Question
	input    textinput.Model
	secret   bool
	fallback string
	done     bool
	canceled bool
	width    int
}

func newInputModel(o *IO, q Question, fallback string, secret bool) inputModel {
	_, _, pointer := o.marks()
	input := textinput.New()
	input.Prompt = Format("<pico-accent>"+pointer+"</pico-accent> ", o.ErrDecorated)
	input.Placeholder = fallback
	if secret {
		input.EchoMode = textinput.EchoPassword
		input.EchoCharacter = '•'
		if o.ASCII {
			input.EchoCharacter = '*'
		}
	}
	input.Focus()
	return inputModel{io: o, q: q, input: input, secret: secret, fallback: fallback}
}

func (m inputModel) Init() tea.Cmd { return nil }

func (m inputModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if size, ok := msg.(tea.WindowSizeMsg); ok {
		m.width = size.Width
	}
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.String() {
		case "enter":
			m.done = true
			return m, tea.Quit
		case "ctrl+c", "esc":
			m.canceled = true
			return m, tea.Quit
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m inputModel) View() tea.View {
	ok, canceled, _ := m.io.marks()
	if m.canceled {
		return tea.NewView(m.render(Indent+"<pico-danger>"+canceled+"</pico-danger> "+m.q.Title+"  <pico-muted>canceled</pico-muted>") + "\n")
	}
	if m.done {
		answer := "<pico-accent>" + Escape(m.input.Value()) + "</pico-accent>"
		switch {
		case m.secret:
			answer = "<pico-muted>hidden</pico-muted>"
		case strings.TrimSpace(m.input.Value()) == "" && m.fallback != "":
			answer = "<pico-accent>" + Escape(m.fallback) + "</pico-accent>"
		case strings.TrimSpace(m.input.Value()) == "":
			answer = "<pico-muted>empty</pico-muted>"
		}
		return tea.NewView(m.render(Indent+"<pico-success>"+ok+"</pico-success> "+m.q.Title+"  "+answer) + "\n")
	}
	lines := questionHead(m.q, false)
	head := m.render(strings.Join(lines, "\n"))
	return tea.NewView(head + "\n" + Indent + "  " + m.input.View())
}

func (m inputModel) render(markup string) string {
	return wrapView(Format(markup, m.io.ErrDecorated), m.width)
}
