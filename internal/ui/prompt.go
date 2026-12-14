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

var (
	yes = lazyregexp.New(`(?i)^y(?:es)?$`)
	no  = lazyregexp.New(`(?i)^no?$`)
)

// Confirm asks a yes/no question. Without interaction it returns the default, as Composer does.
func (o *IO) Confirm(ctx context.Context, q Question, fallback bool) (bool, error) {
	if !o.Interactive {
		return fallback, nil
	}
	defer o.blockedOn(q.Composer, KindPermission)()
	if o.picoPrompt(q) {
		if q.Choices == nil {
			q.Choices = []Choice{{Key: "y", Label: "Yes"}, {Key: "n", Label: "No"}}
		}
		initial := q.Choices[len(q.Choices)-1].Key
		if fallback {
			initial = q.Choices[0].Key
		}
		answer, err := o.choose(ctx, q, initial)
		return answer == q.Choices[0].Key, err
	}
	// Composer's StrictConfirmationQuestion takes yes, y, no or n, and asks again after any other answer.
	for {
		answer, err := o.prompt(ctx, q, false)
		if err != nil {
			return false, err
		}
		if ok, valid := confirmed(answer, fallback); valid {
			return ok, nil
		}
		o.WriteError("<error>Please answer yes, y, no, or n.</error>")
	}
}

// confirmed follows Symfony's StrictConfirmationQuestion: yes or y, no or n, any case, and the default for an
// empty answer. valid is false for any other answer.
func confirmed(answer string, fallback bool) (ok, valid bool) {
	switch answer = strings.TrimSpace(answer); {
	case answer == "":
		return fallback, true
	case yes.MatchString(answer):
		return true, true
	case no.MatchString(answer):
		return false, true
	}
	return false, false
}

// Choose asks for one of the choices' keys. Composer's text takes any answer, which the caller validates
// as Composer does. Without interaction it returns the default.
func (o *IO) Choose(ctx context.Context, q Question, fallback string) (string, error) {
	if !o.Interactive {
		return fallback, nil
	}
	defer o.blockedOn(q.Composer, KindQuestion)()
	if o.picoPrompt(q) {
		return o.choose(ctx, q, fallback)
	}
	answer, err := o.prompt(ctx, q, false)
	if err != nil {
		return "", err
	}
	if answer = strings.TrimSpace(answer); answer == "" {
		return fallback, nil
	}
	return answer, nil
}

// Ask asks for a line of text. An empty answer, or no interaction, gives the default.
func (o *IO) Ask(ctx context.Context, q Question, fallback string) (string, error) {
	if !o.Interactive {
		return fallback, nil
	}
	defer o.blockedOn(q.Composer, KindQuestion)()
	var answer string
	var err error
	if o.picoPrompt(q) {
		answer, err = o.input(ctx, q, fallback, false)
	} else {
		answer, err = o.prompt(ctx, q, false)
	}
	if err != nil {
		return "", err
	}
	if answer = strings.TrimSpace(answer); answer == "" {
		return fallback, nil
	}
	return answer, nil
}

// AskValid asks until validate accepts the answer, as Composer's askAndValidate does. validate gets the
// trimmed answer, or fallback when the answer is empty, and returns the value to use. Composer's text prints
// each error and asks again; attempts limits the tries, with 0 for no limit, and the last error is returned
// once they run out. Pico's design shows the error under the answer until it is fixed. Without
// interaction it returns fallback as it is.
func (o *IO) AskValid(ctx context.Context, q Question, fallback string, attempts int, validate func(string) (string, error)) (string, error) {
	if !o.Interactive {
		return fallback, nil
	}
	defer o.blockedOn(q.Composer, KindQuestion)()
	if o.picoPrompt(q) {
		model := newInputModel(o, q, fallback, false)
		model.validate = validate
		final, err := o.runPrompt(ctx, model)
		if err != nil {
			return "", err
		}
		m := final.(inputModel)
		if m.canceled {
			return "", ErrCanceled
		}
		return m.result, nil
	}
	var last error
	for try := 0; attempts == 0 || try < attempts; try++ {
		if last != nil {
			o.WriteError("<error>" + Escape(last.Error()) + "</error>")
		}
		answer, err := o.prompt(ctx, q, false)
		if err != nil {
			return "", err
		}
		if answer = strings.TrimSpace(answer); answer == "" {
			answer = fallback
		}
		value, err := validate(answer)
		if err == nil {
			return value, nil
		}
		last = err
	}
	return "", last
}

// AskSecret asks for text without echoing it. Without interaction it returns an empty string.
func (o *IO) AskSecret(ctx context.Context, q Question) (string, error) {
	if !o.Interactive {
		return "", nil
	}
	defer o.blockedOn(q.Composer, KindAuth)()
	if o.picoPrompt(q) {
		return o.input(ctx, q, "", true)
	}
	return o.prompt(ctx, q, true)
}

func (o *IO) choose(ctx context.Context, q Question, fallback string) (string, error) {
	final, err := o.runPrompt(ctx, newSelectModel(o, q, fallback))
	if err != nil {
		return "", err
	}
	m := final.(selectModel)
	if m.canceled {
		return "", ErrCanceled
	}
	return q.Choices[m.cursor].Key, nil
}

func (o *IO) input(ctx context.Context, q Question, fallback string, secret bool) (string, error) {
	final, err := o.runPrompt(ctx, newInputModel(o, q, fallback, secret))
	if err != nil {
		return "", err
	}
	m := final.(inputModel)
	if m.canceled {
		return "", ErrCanceled
	}
	return m.input.Value(), nil
}

// prompt asks in Composer's text, after its lead line.
func (o *IO) prompt(ctx context.Context, q Question, secret bool) (string, error) {
	if q.Lead != "" {
		o.flushView()
		o.WriteError(q.Lead)
	}
	if !o.Terminal {
		o.flushView()
		answer, err := o.promptLine(Sanitize(q.Composer))
		if secret && err == nil {
			// Symfony's getHiddenResponse ends the line, since a hidden answer's Enter is not echoed.
			write(o.Err, "\n")
		}
		return answer, err
	}
	final, err := o.runPrompt(ctx, newPromptModel(Format(Sanitize(q.Composer), o.ErrDecorated), secret))
	if err != nil {
		return "", err
	}
	result := final.(promptModel)
	if result.canceled {
		return "", ErrCanceled
	}
	return result.input.Value(), nil
}

// flushView draws the warnings waiting for the view's next line, which belong before the question they
// lead to.
func (o *IO) flushView() {
	o.ReleaseWarnings()
	if view, ok := o.View.(interface{ Flush() }); ok {
		view.Flush()
	}
}

// runPrompt runs an inline prompt on stderr. It never takes the whole screen.
func (o *IO) runPrompt(ctx context.Context, model tea.Model) (tea.Model, error) {
	o.flushView()
	// The question takes the status line's place until it is answered.
	defer o.Pause()()
	o.mu.Lock()
	_, pico := model.(interface{ settled() bool })
	if pico && !o.headerLast && !o.afterCard {
		model = gapped{model}
	}
	if o.headerLast {
		o.headerLast = false
		write(o.Err, "\n")
	}
	o.mu.Unlock()
	program := tea.NewProgram(model,
		tea.WithContext(ctx),
		tea.WithInput(o.In),
		tea.WithOutput(o.Err),
		tea.WithoutSignalHandler(),
	)
	final, err := program.Run()
	if g, ok := final.(gapped); ok {
		final = g.Model
	}
	// The prompt's own line now ends stderr.
	o.mu.Lock()
	o.afterCard = false
	o.mu.Unlock()
	if err != nil {
		if errors.Is(err, tea.ErrInterrupted) || errors.Is(err, context.Canceled) {
			return nil, ErrCanceled
		}
		return nil, err
	}
	return final, nil
}

// ErrAborted means input ended before an answer, as Symfony's "Aborted." error does.
var ErrAborted = errors.New("Aborted.") //nolint:staticcheck // Symfony's exact message.

// promptLine asks without redrawing, for an interactive session whose stdin or stderr is not a terminal.
// It reads one byte at a time so input after the answer stays unread.
func (o *IO) promptLine(question string) (string, error) {
	o.ReleaseWarnings()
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
