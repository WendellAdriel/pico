//go:build unix

package transport

import "golang.org/x/sys/unix"

// uname returns what PHP's php_uname('s') and php_uname('r') report.
func uname() (string, string) {
	var u unix.Utsname
	if err := unix.Uname(&u); err != nil {
		return "Unknown", "Unknown"
	}
	return unix.ByteSliceToString(u.Sysname[:]), unix.ByteSliceToString(u.Release[:])
}
