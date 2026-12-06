package workspace

import (
	"context"
	"time"
)

// Outcome is how a member's run ended.
type Outcome int

const (
	// Succeeded means the command exited with 0.
	Succeeded Outcome = iota
	// Failed means the command exited with another code or could not start.
	Failed
	// Skipped means the command never started: a dependency failed, an earlier member failed without
	// --keep-going, or the run was canceled.
	Skipped
	// Interrupted means the command did not succeed after the run was canceled while it ran.
	Interrupted
)

// interruptedCode is the exit code of a member that SIGINT ended, 128 plus its number as shells report it.
const interruptedCode = 130

// cancelWait bounds how long a member that SIGINT ended waits for the run's own cancel before it counts as
// failed: the terminal sends Ctrl-C to both at once, and the member may end first.
const cancelWait = time.Second

// Result is one member's run.
type Result struct {
	Member  *Member
	Outcome Outcome
	// Code is the exit code of a run that ended, and Err an error that kept it from running.
	Code    int
	Err     error
	Elapsed time.Duration
}

// RunOptions bound a run: how many members run at once and whether a failure stops new starts.
type RunOptions struct {
	Jobs      int
	KeepGoing bool
	// Started and Finished are called as members start and end, one at a time, in the order things
	// happen. Finished is also called for skipped members.
	Started  func(i int)
	Finished func(i int, r Result)
}

// Run runs the members of order, a plan from Order, with run. A member starts once the selected members
// it depends on have succeeded; the members of a cycle run one after another in their planned order. It
// returns a result for every member, in plan order.
func (ws *Workspace) Run(ctx context.Context, order []*Member, opts RunOptions, run func(ctx context.Context, m *Member) (int, error)) []Result {
	waits := ws.waits(order)
	results := make([]Result, len(order))
	const (
		pending = iota
		running
		ended
	)
	state := make([]int, len(order))
	finished := make(chan int)
	active, stopped := 0, false
	jobs := max(opts.Jobs, 1)
	finish := func(i int, r Result) {
		state[i], results[i] = ended, r
		if r.Outcome == Failed && !opts.KeepGoing {
			stopped = true
		}
		if opts.Finished != nil {
			opts.Finished(i, r)
		}
	}
	for {
		for i, m := range order {
			if state[i] != pending {
				continue
			}
			ready, blocked := true, false
			for _, w := range waits[i] {
				switch {
				case state[w] != ended:
					ready = false
				case results[w].Outcome != Succeeded:
					blocked = true
				}
			}
			switch {
			case blocked || stopped || ctx.Err() != nil:
				// Skipping happens only once nothing earlier is still running, so the order of the
				// Finished calls follows the plan where it can.
				if blocked || active == 0 {
					finish(i, Result{Member: m, Outcome: Skipped})
				}
			case ready && active < jobs:
				state[i] = running
				active++
				if opts.Started != nil {
					opts.Started(i)
				}
				go func() {
					start := time.Now()
					code, err := run(ctx, m)
					elapsed := time.Since(start)
					if code == interruptedCode && ctx.Err() == nil {
						// The terminal's Ctrl-C can end a member before it reaches this run as a cancel.
						select {
						case <-ctx.Done():
						case <-time.After(cancelWait):
						}
					}
					results[i] = Result{Member: m, Outcome: Succeeded, Code: code, Err: err, Elapsed: elapsed}
					switch {
					case code == 0 && err == nil:
					case ctx.Err() != nil:
						results[i].Outcome = Interrupted
					default:
						results[i].Outcome = Failed
					}
					finished <- i
				}()
			}
		}
		if active == 0 {
			if done := allEnded(state, ended); done {
				return results
			}
			continue
		}
		i := <-finished
		active--
		finish(i, results[i])
	}
}

func allEnded(state []int, ended int) bool {
	for _, s := range state {
		if s != ended {
			return false
		}
	}
	return true
}

// waits lists, for each member of order, the indexes of the members it waits for: the selected members
// it depends on outside its cycle, and the member before it in its cycle.
func (ws *Workspace) waits(order []*Member) [][]int {
	index := map[*Member]int{}
	for i, m := range order {
		index[m] = i
	}
	groupOf := map[*Member]int{}
	for g, group := range ws.components() {
		for _, m := range group {
			groupOf[m] = g
		}
	}
	waits := make([][]int, len(order))
	for i, m := range order {
		for _, name := range m.Dependencies {
			dep := ws.byName[name]
			if j, selected := index[dep]; selected && groupOf[dep] != groupOf[m] {
				waits[i] = append(waits[i], j)
			}
		}
		for j := i - 1; j >= 0; j-- {
			if groupOf[order[j]] == groupOf[m] {
				waits[i] = append(waits[i], j)
				break
			}
		}
	}
	return waits
}
