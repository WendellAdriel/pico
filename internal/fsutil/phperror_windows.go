//go:build windows

package fsutil

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// errnoMessages is php_win32_code_to_errno (win32/winutil.c) followed by the C runtime's strerror: PHP
// turns a failed Windows call into an errno, and its stream errors print that errno's text. Codes PHP
// does not list, and the ECURDIR and ETIME entries the C runtime has no text for, become EINVAL.
var errnoMessages = func() map[syscall.Errno]string {
	table := []struct {
		message string
		codes   []syscall.Errno
	}{
		{"Invalid argument", []syscall.Errno{1, 12, 13, 37, 87, 124, 131, 1004, 1113}},
		{"No such file or directory", []syscall.Errno{2, 3, 15, 18, 53, 67, 123, 126, 127, 161, 1168}},
		{"Too many open files", []syscall.Errno{4}},
		{"Permission denied", []syscall.Errno{5, 33, 65, 82, 83, 108, 132, 158, 167, 1224, 1314}},
		{"Bad file descriptor", []syscall.Errno{6, 114, 130}},
		{"Not enough space", []syscall.Errno{7, 8, 9, 14, 1816}},
		{"Arg list too long", []syscall.Errno{10}},
		{"Exec format error", []syscall.Errno{11}},
		{"Cross-device link", []syscall.Errno{17}},
		{"Read-only file system", []syscall.Errno{19}},
		{"No such device or address", []syscall.Errno{20, 27, 34}},
		{"Resource device", []syscall.Errno{21, 28}},
		{"Input/output error", []syscall.Errno{22, 23, 24, 25, 26, 29, 30, 31, 735}},
		{"Resource temporarily unavailable", []syscall.Errno{32, 89, 164, 215, 996, 997}},
		{"Too many open files in system", []syscall.Errno{35, 36}},
		{"No space left on device", []syscall.Errno{38, 112}},
		{"Function not implemented", []syscall.Errno{50}},
		{"File exists", []syscall.Errno{80, 183}},
		{"Broken pipe", []syscall.Errno{109}},
		{"Filename too long", []syscall.Errno{111, 206}},
		{"Result too large", []syscall.Errno{122}},
		{"No child processes", []syscall.Errno{128, 129}},
		{"Directory not empty", []syscall.Errno{145}},
		{"Not a directory", []syscall.Errno{267}},
		{"Is a directory", []syscall.Errno{336}},
	}
	messages := map[syscall.Errno]string{}
	for _, row := range table {
		for _, code := range row.codes {
			messages[code] = row.message
		}
	}
	return messages
}()

func errnoMessage(errno syscall.Errno) string {
	if message, ok := errnoMessages[errno]; ok {
		return message
	}
	return "Invalid argument"
}

// errorDirectory is ERROR_DIRECTORY, which FindFirstFileExW reports for a file opened as a directory.
const errorDirectory = syscall.Errno(267)

// directoryWarning is php_win32_docref1_from_error after opendir fails: the Windows message without its
// final period, with two more characters cut off as PHP does, and the error code.
func directoryWarning(path string, err error) string {
	if info, statErr := os.Stat(path); statErr != nil {
		err = statErr
	} else if !info.IsDir() {
		err = errorDirectory
	}
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return capitalize(err.Error())
	}
	message := strings.TrimRight(errno.Error(), "\r\n.")
	if len(message) >= 2 {
		message = message[:len(message)-2]
	}
	return message + " (code: " + strconv.FormatUint(uint64(errno), 10) + ")"
}
