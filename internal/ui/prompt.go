package ui

import (
	"context"
	"errors"
	"io"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
)

// ErrCanceled means the person ended a prompt with Ctrl-C or Esc.
var ErrCanceled = errors.New("canceled")

var yes = lazyregexp.New(`(?i)^y`)

// Confirm asks a yes/no question. Without interaction it returns the default, as Composer does.
func (o *IO) Confirm(ctx context.Context, question string, fallback bool) (bool, error) {
	if !o.Interactive {
		return fallback, nil
	}
	defer o.blockedOn(question, KindPermission)()
	answer, err := o.prompt(ctx, question, false)
	if err != nil {
		return false, err
	}
	return confirmed(answer, fallback), nil
}

// confirmed follows Symfony's ConfirmationQuestion: answers starting with "y" mean yes.
func confirmed(answer string, fallback bool) bool {
	answer = strings.TrimSpace(answer)
	if !fallback {
		return answer != "" && yes.MatchString(answer)
	}
	return answer == "" || yes.MatchString(answer)
}

// Ask asks for a line of text. An empty answer, or no interaction, gives the default.
func (o *IO) Ask(ctx context.Context, question, fallback string) (string, error) {
	if !o.Interactive {
		return fallback, nil
	}
	defer o.blockedOn(question, KindQuestion)()
	answer, err := o.prompt(ctx, question, false)
	if err != nil {
		return "", err
	}
	if answer = strings.TrimSpace(answer); answer == "" {
		return fallback, nil
	}
	return answer, nil
}

// AskSecret asks for text without echoing it. Without interaction it returns an empty string.
func (o *IO) AskSecret(ctx context.Context, question string) (string, error) {
	if !o.Interactive {
		return "", nil
	}
	defer o.blockedOn(question, KindAuth)()
	return o.prompt(ctx, question, true)
}

func (o *IO) prompt(ctx context.Context, question string, secret bool) (string, error) {
	// Warnings waiting for the view's next line belong before the question they lead to.
	if view, ok := o.View.(interface{ Flush() }); ok {
		view.Flush()
	}
	if !o.Terminal {
		return o.promptLine(question)
	}
	model := newPromptModel(Format(question, o.ErrDecorated), secret)
	program := tea.NewProgram(model,
		tea.WithContext(ctx),
		tea.WithInput(o.In),
		tea.WithOutput(o.Err),
		tea.WithoutSignalHandler(),
	)
	final, err := program.Run()
	if err != nil {
		if errors.Is(err, tea.ErrInterrupted) || errors.Is(err, context.Canceled) {
			return "", ErrCanceled
		}
		return "", err
	}
	result := final.(promptModel)
	if result.canceled {
		return "", ErrCanceled
	}
	return result.input.Value(), nil
}

// ErrAborted means input ended before an answer, as Symfony's "Aborted." error does.
var ErrAborted = errors.New("Aborted.") //nolint:staticcheck // Symfony's exact message.

// promptLine asks without redrawing, for an interactive session whose stdin or stderr is not a terminal.
// It reads one byte at a time so input after the answer stays unread.
func (o *IO) promptLine(question string) (string, error) {
	write(o.Err, Format(question, o.ErrDecorated))
	var line []byte
	buf := make([]byte, 1)
	for {
		n, err := o.In.Read(buf)
		if n == 1 {
			if buf[0] == '\n' {
				return strings.TrimSuffix(string(line), "\r"), nil
			}
			line = append(line, buf[0])
			continue
		}
		if err != nil {
			if len(line) > 0 {
				return string(line), nil
			}
			if errors.Is(err, io.EOF) {
				return "", ErrAborted
			}
			return "", err
		}
	}
}

// promptModel is a one-line inline prompt. It never takes the whole screen.
type promptModel struct {
	question string
	input    textinput.Model
	secret   bool
	done     bool
	canceled bool
	// width is the terminal width. The inline renderer cuts longer lines, so the view wraps at it.
	width int
}

func newPromptModel(question string, secret bool) promptModel {
	input := textinput.New()
	input.Prompt = ""
	if secret {
		input.EchoMode = textinput.EchoNone
	}
	input.Focus()
	return promptModel{question: question, input: input, secret: secret}
}

func (m promptModel) Init() tea.Cmd {
	return nil
}

func (m promptModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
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

func (m promptModel) View() tea.View {
	if m.done || m.canceled {
		answer := m.input.Value()
		if m.secret || m.canceled {
			answer = ""
		}
		return tea.NewView(m.wrap(m.question+answer) + "\n")
	}
	return tea.NewView(m.wrap(m.question + m.input.View()))
}

func (m promptModel) wrap(text string) string {
	if m.width <= 0 {
		return text
	}
	return ansi.Wrap(text, m.width, "")
}
