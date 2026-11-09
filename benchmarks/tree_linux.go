//go:build linux

package benchmarks

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// treeSampleInterval is short enough to catch PHP child processes that live for tens of milliseconds.
const treeSampleInterval = 5 * time.Millisecond

// sampleTree polls the summed RSS of pid and all its descendants until stop is called,
// and stop returns the highest sum seen, in KB.
func sampleTree(pid int) (stop func() int64) {
	done := make(chan struct{})
	result := make(chan int64)
	go func() {
		var peak int64
		ticker := time.NewTicker(treeSampleInterval)
		defer ticker.Stop()
		for {
			peak = max(peak, treeRSSKB(pid))
			select {
			case <-done:
				result <- peak
				return
			case <-ticker.C:
			}
		}
	}()
	return func() int64 {
		close(done)
		return <-result
	}
}

func treeRSSKB(root int) int64 {
	pageKB := int64(os.Getpagesize() / 1024)
	var total int64
	queue := []int{root}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		statm, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/statm") // #nosec G703 -- the path is built from a process ID.
		if err != nil {
			continue
		}
		if fields := strings.Fields(string(statm)); len(fields) > 1 {
			pages, _ := strconv.ParseInt(fields[1], 10, 64)
			total += pages * pageKB
		}
		queue = append(queue, children(pid)...)
	}
	return total
}

// children reads every thread's children file, because a multi-threaded tool can start processes from any thread.
func children(pid int) []int {
	tasks, _ := filepath.Glob("/proc/" + strconv.Itoa(pid) + "/task/*/children")
	var pids []int
	for _, task := range tasks {
		data, err := os.ReadFile(task) // #nosec G703 -- task comes from a /proc glob.
		if err != nil {
			continue
		}
		for _, field := range strings.Fields(string(data)) {
			if child, err := strconv.Atoi(field); err == nil {
				pids = append(pids, child)
			}
		}
	}
	return pids
}
