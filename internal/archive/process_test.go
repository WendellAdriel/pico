package archive

import "testing"

// The extraction tools run at most as many at once as Composer's ProcessExecutor allows.
func TestMaxProcessesFollowsComposer(t *testing.T) {
	for value, want := range map[string]int{"": 10, "abc": 10, "4": 4, " 4": 4, "0": 1, "-3": 1, "99": 50, "2.9": 2, "1e1": 10} {
		getenv := func(string) string { return value }
		if got := maxProcesses(getenv); got != want {
			t.Errorf("COMPOSER_MAX_PARALLEL_PROCESSES=%q: %d, want %d", value, got, want)
		}
	}
}
