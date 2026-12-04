package benchmarks

import (
	"errors"
	"os"
	"runtime"
	"syscall"

	_ "github.com/WendellAdriel/pico/internal/oscheck"
)

type fileID struct{ device, inode uint64 }

// maxRSSKB reports wait4's ru_maxrss: the peak RSS of the largest single process among the
// command and the descendants it waited for, not their combined memory.
func maxRSSKB(state *os.ProcessState) int64 {
	usage, ok := state.SysUsage().(*syscall.Rusage)
	if !ok {
		return 0
	}
	if runtime.GOOS == "darwin" {
		// macOS reports ru_maxrss in bytes, Linux in kilobytes.
		return int64(usage.Maxrss) / 1024
	}
	return int64(usage.Maxrss)
}

func allocation(_ string, info os.FileInfo) (fileID, int64, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fileID{}, 0, errors.New("no stat data for " + info.Name())
	}
	return fileID{uint64(stat.Dev), stat.Ino}, stat.Blocks * 512, nil
}
