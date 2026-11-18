package ui

import (
	"context"
	"fmt"
	"io"
	"strings"

	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// live runs the status line under a command view: a spinner with the step in progress and, while
// packages install, a bar. Finished lines print above it and stay in the scrollback.
type live struct {
	program *tea.Program
	stopped chan struct{}
	// out takes the lines once the program has stopped, as it does when Ctrl-C cancels the command.
	out io.Writer
}

type liveStatus struct {
	text        string
	done, total int
}

type liveQuit struct{}

func startLive(ctx context.Context, o *IO) *live {
	model := liveModel{
		spinner: spinner.New(spinner.WithSpinner(spinner.MiniDot), spinner.WithStyle(lipgloss.NewStyle().Foreground(accent))),
		bar:     progress.New(barOptions(o.ASCII)...),
		width:   o.Width,
	}
	if o.ASCII {
		model.spinner.Spinner = spinner.Line
	}
	l := &live{stopped: make(chan struct{}), out: o.Err}
	l.program = tea.NewProgram(model, tea.WithContext(ctx), tea.WithInput(nil), tea.WithOutput(o.Err), tea.WithoutSignalHandler())
	go func() {
		defer close(l.stopped)
		_, _ = l.program.Run()
	}()
	return l
}

// println prints a finished line above the status line.
func (l *live) println(text string) {
	select {
	case <-l.stopped:
		write(l.out, text)
	default:
		l.program.Send(tea.Println(strings.TrimSuffix(text, "\n"))())
	}
}

func barOptions(ascii bool) []progress.Option {
	options := []progress.Option{progress.WithWidth(24), progress.WithoutPercentage()}
	if ascii {
		options = append(options, progress.WithFillCharacters('#', '-'))
	}
	return options
}

func (l *live) status(s liveStatus) {
	l.program.Send(s)
}

// stop clears the status line and waits until the terminal is restored.
func (l *live) stop() {
	l.program.Send(liveQuit{})
	<-l.stopped
}

type liveModel struct {
	spinner spinner.Model
	bar     progress.Model
	status  liveStatus
	width   int
	quit    bool
}

func (m liveModel) Init() tea.Cmd {
	return m.spinner.Tick
}

func (m liveModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
	case liveStatus:
		m.status = msg
	case liveQuit:
		m.quit = true
		return m, tea.Quit
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m liveModel) View() tea.View {
	if m.quit || m.status.text == "" {
		return tea.NewView("")
	}
	line := "  " + m.spinner.View() + " " + m.status.text
	if m.status.total > 0 {
		count := fmt.Sprintf("%d/%d", m.status.done, m.status.total)
		// A narrow terminal gets the count alone rather than a bar that wraps.
		if m.width >= 60 {
			line += "  " + m.bar.ViewAs(float64(m.status.done)/float64(m.status.total))
		}
		line += "  " + Format("<pico-muted>"+count+"</pico-muted>", true)
	}
	return tea.NewView(line)
}
