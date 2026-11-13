package store

import (
	"os/signal"
	"syscall"

	"golang.org/x/sys/unix"
)

// limitFileSize makes writes past size fail with EFBIG, as a full disk fails them with ENOSPC.
func limitFileSize(size uint64) {
	signal.Ignore(syscall.SIGXFSZ)
	_ = unix.Setrlimit(unix.RLIMIT_FSIZE, &unix.Rlimit{Cur: size, Max: size})
}
