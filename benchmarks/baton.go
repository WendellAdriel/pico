package benchmarks

import "sync"

// Baton interleaves two suites run by run in ABBA order (A, B, B, A, A, B, ...), so drift on the machine
// falls on both sides alike: only the suite holding it works, and it may hand the baton over after each
// measured run. Setup work happens while holding it too, so the two never overlap. When one suite
// finishes, the other keeps the baton to the end.
type Baton struct {
	mu   sync.Mutex
	cond *sync.Cond
	turn int
	runs int
	done [2]bool
}

func NewBaton() *Baton {
	b := &Baton{}
	b.cond = sync.NewCond(&b.mu)
	return b
}

// wait blocks until side holds the baton.
func (b *Baton) wait(side int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for b.turn != side && !b.done[1-side] {
		b.cond.Wait()
	}
}

// pass records a measured run and, after every other one, gives the baton to the other side, then waits
// for it to come back.
func (b *Baton) pass(side int) {
	b.mu.Lock()
	b.runs++
	if b.runs%2 == 1 {
		b.turn = 1 - side
		b.cond.Broadcast()
	}
	b.mu.Unlock()
	b.wait(side)
}

// finish marks side done and lets the other side run without waiting.
func (b *Baton) finish(side int) {
	b.mu.Lock()
	b.done[side] = true
	b.turn = 1 - side
	b.cond.Broadcast()
	b.mu.Unlock()
}

// handOver is called after each measured run.
func (s *Suite) handOver() {
	if s.Baton != nil {
		s.Baton.pass(s.Side)
	}
}
