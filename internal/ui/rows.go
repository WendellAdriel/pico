package ui

import (
	"context"
	"strings"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// LiveRows redraws a block of lines on stderr while a run goes on, such as one row per workspace member.
type LiveRows struct {
	program *tea.Program
	stopped chan struct{}
}

type rowsQuit struct{}

// StartRows draws the lines render returns, given the spinner's current frame, until Stop. It keeps
// drawing after ctx is canceled, so the rows show the run winding down.
func (o *IO) StartRows(ctx context.Context, render func(spin string) []string) *LiveRows {
	model := rowsModel{
		spinner: spinner.New(spinner.WithSpinner(spinner.MiniDot), spinner.WithStyle(lipgloss.NewStyle().Foreground(accent))),
		render:  render,
		width:   o.Width,
	}
	if o.ASCII {
		model.spinner.Spinner = spinner.Line
	}
	r := &LiveRows{stopped: make(chan struct{})}
	r.program = tea.NewProgram(model, tea.WithContext(context.WithoutCancel(ctx)), tea.WithInput(nil), tea.WithOutput(o.Err), tea.WithoutSignalHandler())
	go func() {
		defer close(r.stopped)
		_, _ = r.program.Run()
	}()
	return r
}

// Stop clears the rows and waits until the terminal is restored.
func (r *LiveRows) Stop() {
	r.program.Send(rowsQuit{})
	<-r.stopped
}

type rowsModel struct {
	spinner spinner.Model
	render  func(spin string) []string
	width   int
	quit    bool
}

func (m rowsModel) Init() tea.Cmd {
	return m.spinner.Tick
}

func (m rowsModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
	case rowsQuit:
		m.quit = true
		return m, tea.Quit
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m rowsModel) View() tea.View {
	if m.quit {
		return tea.NewView("")
	}
	lines := m.render(m.spinner.View())
	if m.width > 0 {
		// A wrapped line would leave a copy behind on every redraw.
		for i, line := range lines {
			lines[i] = ansi.Truncate(line, m.width-1, "…")
		}
	}
	return tea.NewView(strings.Join(lines, "\n"))
}
