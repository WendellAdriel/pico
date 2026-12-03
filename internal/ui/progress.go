package ui

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"charm.land/bubbles/v2/progress"
	tea "charm.land/bubbletea/v2"
)

// progressInterval caps redraws, so a fast producer never floods the terminal.
const progressInterval = 100 * time.Millisecond

// Progress is a progress line on stderr. Add only stores a counter, so callers never block on the terminal
// however often they report, and the bar redraws at most every progressInterval.
type Progress struct {
	label   string
	total   int64
	done    atomic.Int64
	program *tea.Program
	stopped chan struct{}
}

// StartProgress shows a progress bar when stderr is an interactive, decorated terminal and stays silent otherwise.
func (o *IO) StartProgress(ctx context.Context, label string, total int64) *Progress {
	p := &Progress{label: label, total: total, stopped: make(chan struct{})}
	if !o.Terminal || !o.ErrDecorated || o.Verbosity < Normal {
		close(p.stopped)
		return p
	}
	o.ReleaseWarnings()
	model := progressModel{progress: p, bar: newProgressBar(o.ASCII), width: 80}
	p.program = tea.NewProgram(model, tea.WithContext(ctx), tea.WithInput(nil), tea.WithOutput(o.Err), tea.WithoutSignalHandler())
	go func() {
		defer close(p.stopped)
		_, _ = p.program.Run()
	}()
	return p
}

func newProgressBar(ascii bool) progress.Model {
	options := []progress.Option{progress.WithWidth(40)}
	if ascii {
		options = append(options, progress.WithFillCharacters('#', '-'))
	}
	return progress.New(options...)
}

func (p *Progress) Add(n int64) {
	p.done.Add(n)
}

// Finish clears the bar, so the caller's result line takes its place, and waits for the renderer to stop.
func (p *Progress) Finish() {
	if p.program != nil {
		p.program.Send(progressDone{})
	}
	<-p.stopped
}

type progressTick struct{}

type progressDone struct{}

type progressModel struct {
	progress *Progress
	bar      progress.Model
	width    int
	finished bool
}

func tick() tea.Cmd {
	return tea.Tick(progressInterval, func(time.Time) tea.Msg { return progressTick{} })
}

func (m progressModel) Init() tea.Cmd {
	return tick()
}

func (m progressModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.bar.SetWidth(max(10, min(40, msg.Width-len(m.progress.label)-8)))
	case progressTick:
		return m, tick()
	case progressDone:
		m.finished = true
		return m, tea.Quit
	}
	return m, nil
}

func (m progressModel) View() tea.View {
	if m.finished {
		return tea.NewView("")
	}
	done, total := m.progress.done.Load(), m.progress.total
	percent := 0.0
	if total > 0 {
		percent = min(1, float64(done)/float64(total))
	}
	line := fmt.Sprintf("%s %3.0f%%", m.progress.label, percent*100)
	// A narrow terminal gets the text alone rather than a bar that wraps.
	if m.width >= len(m.progress.label)+20 {
		line = m.progress.label + " " + m.bar.ViewAs(percent)
	}
	return tea.NewView(line)
}
