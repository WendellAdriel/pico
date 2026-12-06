package benchmarks

import (
	"strings"
	"sync"
	"testing"
)

func TestBatonInterleavesRunsAndLetsTheLongerSuiteFinish(t *testing.T) {
	baton := NewBaton()
	var mu sync.Mutex
	var order []string
	run := func(side, runs int, name string) {
		s := &Suite{Baton: baton, Side: side}
		baton.wait(side)
		defer baton.finish(side)
		for range runs {
			mu.Lock()
			order = append(order, name)
			mu.Unlock()
			s.handOver()
		}
	}
	var wg sync.WaitGroup
	wg.Go(func() { run(1, 2, "B") })
	wg.Go(func() { run(0, 4, "A") })
	wg.Wait()
	if got := strings.Join(order, ""); got != "ABBAAA" {
		t.Fatalf("runs went %s, want ABBAAA", got)
	}
}
