//go:build !windows

package fsutil

import (
	"errors"
	"syscall"
)

// errnoMessage is the C library's strerror text, which Go's errno messages match apart from the case.
func errnoMessage(errno syscall.Errno) string {
	return capitalize(errno.Error())
}

func directoryWarning(_ string, err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return "Failed to open directory: " + errnoMessage(errno)
	}
	return "Failed to open directory: " + capitalize(err.Error())
}
