package ui

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"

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
	// Lines wait in pending until the renderer has drawn: before its first frame it sizes the screen to
	// the whole terminal, and a printed line lands at the top, pushing what was there off the bottom.
	mu      sync.Mutex
	ready   chan struct{}
	pending []string
	// quitting is set when stop asks the program to end: lines sent after that would be lost, so they
	// wait in pending for stop to write.
	quitting bool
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
	l := &live{stopped: make(chan struct{}), out: o.Err, ready: make(chan struct{})}
	model.drawn = func() { close(l.ready) }
	l.program = tea.NewProgram(model, tea.WithContext(ctx), tea.WithInput(nil), tea.WithOutput(o.Err), tea.WithoutSignalHandler())
	go func() {
		defer close(l.stopped)
		_, _ = l.program.Run()
	}()
	go func() {
		select {
		case <-l.ready:
			l.mu.Lock()
			defer l.mu.Unlock()
			if l.quitting {
				return
			}
			for _, text := range l.pending {
				l.insert(text)
			}
			l.pending = nil
		case <-l.stopped:
		}
	}()
	return l
}

// println prints a finished line above the status line.
func (l *live) println(text string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	select {
	case <-l.stopped:
		l.drain()
		write(l.out, text)
		return
	default:
	}
	select {
	case <-l.ready:
		if !l.quitting {
			l.insert(text)
			return
		}
	default:
	}
	l.pending = append(l.pending, text)
}

func (l *live) insert(text string) {
	l.program.Send(tea.Println(strings.TrimSuffix(text, "\n"))())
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
	l.mu.Lock()
	l.quitting = true
	l.program.Send(liveQuit{})
	l.mu.Unlock()
	<-l.stopped
	l.mu.Lock()
	defer l.mu.Unlock()
	l.drain()
}

// drain writes the lines still waiting once the program has stopped. The caller holds mu.
func (l *live) drain() {
	for _, text := range l.pending {
		write(l.out, text)
	}
	l.pending = nil
}

type liveModel struct {
	spinner spinner.Model
	bar     progress.Model
	status  liveStatus
	width   int
	quit    bool
	// drawn is called on the second spinner tick. The first comes from Init at once, the second a
	// spinner frame later, after the renderer has drawn.
	drawn func()
	ticks int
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
		if m.ticks++; m.ticks == 2 {
			m.drawn()
		}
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
