package script

import (
	"os"
	"strconv"
	"strings"
)

// parentPIDs maps every running process to its parent, read from /proc.
func parentPIDs() map[int]int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	parents := map[int]int{}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile("/proc/" + entry.Name() + "/stat") // #nosec G304 -- a /proc path built from a process ID.
		if err != nil {
			continue
		}
		// The command name may hold spaces and parentheses, so the fields start after the last ")".
		fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
		if len(fields) < 2 {
			continue
		}
		if ppid, err := strconv.Atoi(fields[1]); err == nil {
			parents[pid] = ppid
		}
	}
	return parents
}
