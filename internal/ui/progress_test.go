package ui

import (
	"bytes"
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestProgressIsSilentWithoutADecoratedTerminal(t *testing.T) {
	for _, o := range []*IO{
		{Terminal: false, ErrDecorated: true, Verbosity: Normal},
		{Terminal: true, ErrDecorated: false, Verbosity: Normal},
		{Terminal: true, ErrDecorated: true, Verbosity: Quiet},
	} {
		var stderr bytes.Buffer
		o.Err = &stderr
		p := o.StartProgress(context.Background(), "Downloading", 10)
		p.Add(10)
		p.Finish()
		if stderr.Len() != 0 {
			t.Errorf("%+v wrote %q", o, stderr.String())
		}
	}
}

func TestProgressViewFitsTheWidth(t *testing.T) {
	p := &Progress{label: "Downloading", total: 4}
	p.Add(1)
	var m tea.Model = progressModel{progress: p, bar: newProgressBar(false), width: 80}
	if view := m.View().Content; !strings.Contains(view, "Downloading ") || !strings.Contains(view, "25%") {
		t.Errorf("wide view %q", view)
	}
	m, _ = m.Update(tea.WindowSizeMsg{Width: 20})
	if view := m.View().Content; view != "Downloading  25%" {
		t.Errorf("narrow view %q", view)
	}
	m, _ = m.Update(progressDone{})
	if view := m.View().Content; view != "" {
		t.Errorf("finished view %q must clear the bar for the result line", view)
	}
}

func TestProgressNeverPassesTheTotal(t *testing.T) {
	p := &Progress{label: "x", total: 2}
	p.Add(5)
	view := progressModel{progress: p, bar: newProgressBar(true), width: 10}.View().Content
	if view != "x 100%" {
		t.Errorf("view %q", view)
	}
}
