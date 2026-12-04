package fsutil

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"

	_ "github.com/WendellAdriel/pico/internal/oscheck"
)

// Umask is the process umask. Linux reports it in /proc/self/status; elsewhere it is read once by
// setting and restoring it, before Pico starts writing files in parallel.
var Umask = sync.OnceValue(func() os.FileMode {
	if f, err := os.Open("/proc/self/status"); err == nil {
		defer func() { _ = f.Close() }()
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			if value, ok := strings.CutPrefix(scanner.Text(), "Umask:"); ok {
				if mask, err := strconv.ParseUint(strings.TrimSpace(value), 8, 32); err == nil {
					return os.FileMode(mask)
				}
			}
		}
	}
	mask := syscall.Umask(0)
	syscall.Umask(mask)
	return os.FileMode(mask)
})
