package version

import (
	"sync"
	"testing"
)

// TestCachedConstraintsAreSafeToShare reads one cached constraint from many goroutines; run it with -race.
func TestCachedConstraintsAreSafeToShare(t *testing.T) {
	const input = "^1.0 || ^3.0, !=3.1"
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			constraint, err := ParseConstraints(input)
			if err != nil {
				t.Error(err)
				return
			}
			_ = constraint.String()
			_ = Match(constraint, OpEQ, "3.2.0.0")
			_ = CompactConstraint(constraint)
			_ = GetIntervals(constraint)
		})
	}
	wg.Wait()
}
