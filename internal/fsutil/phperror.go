package fsutil

import (
	"errors"
	"strings"
	"syscall"
)

// DirectoryWarning is the warning PHP's directory functions raise for a directory they cannot open.
func DirectoryWarning(path string, err error) string {
	return directoryWarning(path, err)
}

// StreamError is the reason PHP gives after "Failed to open stream: " when it cannot open a file.
func StreamError(err error) string {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return err.Error()
	}
	return errnoMessage(errno)
}

func capitalize(text string) string {
	if text == "" {
		return text
	}
	return strings.ToUpper(text[:1]) + text[1:]
}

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
