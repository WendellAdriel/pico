package workspace

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// recorder runs members with fake exit codes and records starts, ends and the most running at once.
type recorder struct {
	mu      sync.Mutex
	events  []string
	running int
	most    int
	codes   map[string]int
	// together holds the first runs until this many run at once, so a test of --jobs needs no timing luck.
	together int
	release  chan struct{}
}

func (r *recorder) run(ctx context.Context, m *Member) (int, error) {
	r.mu.Lock()
	r.events = append(r.events, "start "+m.Name)
	r.running++
	r.most = max(r.most, r.running)
	if r.release != nil && r.running == r.together {
		close(r.release)
		r.release = nil
	}
	release := r.release
	r.mu.Unlock()
	if release != nil {
		select {
		case <-release:
		case <-time.After(5 * time.Second):
		}
	}
	select {
	case <-time.After(20 * time.Millisecond):
	case <-ctx.Done():
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.running--
	r.events = append(r.events, "end "+m.Name)
	return r.codes[m.Name], ctx.Err()
}

func (r *recorder) index(event string) int { return slices.Index(r.events, event) }

func outcomes(results []Result) string {
	var out []string
	for _, r := range results {
		out = append(out, strings.TrimPrefix(r.Member.Name, "acme/")+"="+[]string{"ok", "failed", "skipped", "interrupted"}[r.Outcome])
	}
	return strings.Join(out, " ")
}

func TestRunStartsMembersAfterTheirDependencies(t *testing.T) {
	ws := graph(t, map[string][]string{
		"api": {"lib"}, "admin": {"lib"}, "lib": {"core"}, "core": nil, "web": nil, "a": {"b"}, "b": {"a"},
	})
	r := &recorder{together: 3, release: make(chan struct{})}
	results := ws.Run(context.Background(), ws.Order(ws.Members), RunOptions{Jobs: 3}, r.run)
	if got := outcomes(results); strings.Contains(got, "failed") || strings.Contains(got, "skipped") {
		t.Fatalf("results %s", got)
	}
	for _, edge := range [][2]string{{"core", "lib"}, {"lib", "api"}, {"lib", "admin"}, {"a", "b"}} {
		if r.index("end acme/"+edge[0]) > r.index("start acme/"+edge[1]) {
			t.Errorf("%s started before %s ended: %v", edge[1], edge[0], r.events)
		}
	}
	if r.most != 3 {
		t.Errorf("at most %d ran at once, want 3", r.most)
	}
	r = &recorder{}
	ws.Run(context.Background(), ws.Order(ws.Members), RunOptions{Jobs: 1}, r.run)
	if r.most != 1 {
		t.Errorf("--jobs 1 ran %d at once", r.most)
	}
}

func TestAFailureStopsNewStartsUnlessKeepGoing(t *testing.T) {
	ws := graph(t, map[string][]string{"api": {"lib"}, "lib": nil, "tool": nil, "web": nil})
	order := ws.Order(ws.Members) // lib, api, tool, web
	r := &recorder{codes: map[string]int{"acme/lib": 2}}
	results := ws.Run(context.Background(), order, RunOptions{Jobs: 1}, r.run)
	if got := outcomes(results); got != "lib=failed api=skipped tool=skipped web=skipped" {
		t.Errorf("stop: %s", got)
	}
	if results[0].Code != 2 {
		t.Errorf("code %d", results[0].Code)
	}
	r = &recorder{codes: map[string]int{"acme/lib": 2}}
	results = ws.Run(context.Background(), order, RunOptions{Jobs: 2, KeepGoing: true}, r.run)
	if got := outcomes(results); got != "lib=failed api=skipped tool=ok web=ok" {
		t.Errorf("--keep-going: %s", got)
	}
	if r.index("start acme/api") >= 0 {
		t.Error("a dependent of a failed member ran")
	}
}

func TestCancelingSkipsWhatHasNotStarted(t *testing.T) {
	ws := graph(t, map[string][]string{"a": nil, "b": nil, "c": nil})
	ctx, cancel := context.WithCancel(context.Background())
	var finished []int
	results := ws.Run(ctx, ws.Order(ws.Members), RunOptions{Jobs: 1,
		Started:  func(int) { cancel() },
		Finished: func(i int, _ Result) { finished = append(finished, i) },
	}, (&recorder{}).run)
	if got := outcomes(results); got != "a=interrupted b=skipped c=skipped" {
		t.Errorf("canceled: %s", got)
	}
	if !slices.Equal(finished, []int{0, 1, 2}) {
		t.Errorf("finished in order %v", finished)
	}
}
