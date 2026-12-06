//go:build linux

package benchmarks

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// treeSampleInterval is short enough to catch PHP child processes that live for tens of milliseconds.
const treeSampleInterval = 5 * time.Millisecond

// sampleTree polls the summed RSS of pid's descendants, and of pid itself unless it is the launcher
// (see launch), until stop is called, and stop returns the highest sum seen, in KB.
func sampleTree(pid int, launcher bool) (stop func() int64) {
	done := make(chan struct{})
	result := make(chan int64)
	go func() {
		var peak int64
		ticker := time.NewTicker(treeSampleInterval)
		defer ticker.Stop()
		for {
			peak = max(peak, treeRSSKB(pid, !launcher))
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

func treeRSSKB(root int, includeRoot bool) int64 {
	pageKB := int64(os.Getpagesize() / 1024)
	var total int64
	queue := []int{root}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if pid == root && !includeRoot {
			queue = append(queue, children(pid)...)
			continue
		}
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

// timeCommand is GNU time, which forks the tool from its own small process and writes the tool's peak RSS.
const timeCommand = "/usr/bin/time"

// launch starts the tool through GNU time. Linux keeps a process's memory high-water mark across execve, so a
// tool started straight from the bench (which grows to hundreds of megabytes serving the mirror) would report
// the bench's peak RSS as its own. GNU time's fork starts from a process of about 2 MB. largest returns the
// peak RSS in KB of the largest single process in the tool's tree, read from the file time writes; launcher
// is true, so the tree's memory leaves time's own process out.
func launch(argv []string) (wrapped []string, launcher bool, largest func() (int64, error), cleanup func(), err error) {
	if _, err := os.Stat(timeCommand); err != nil {
		return nil, false, nil, nil, fmt.Errorf("benchmarks on Linux need GNU time at %s to measure memory: %w", timeCommand, err)
	}
	file, err := os.CreateTemp("", "bench-maxrss-")
	if err != nil {
		return nil, false, nil, nil, err
	}
	_ = file.Close()
	largest = func() (int64, error) {
		data, err := os.ReadFile(file.Name())
		if err != nil {
			return 0, err
		}
		// After a failure, time writes "Command exited with non-zero status N" before the format's line.
		lines := strings.Fields(strings.TrimSpace(string(data)))
		if len(lines) == 0 {
			return 0, fmt.Errorf("%s wrote no peak RSS", timeCommand)
		}
		return strconv.ParseInt(lines[len(lines)-1], 10, 64)
	}
	wrapped = append([]string{timeCommand, "-f", "%M", "-o", file.Name()}, argv...)
	return wrapped, true, largest, func() { _ = os.Remove(file.Name()) }, nil
}
