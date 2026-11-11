package transport

import (
	"strconv"

	"golang.org/x/sys/windows"
)

// uname returns what PHP's php_uname('s') and php_uname('r') report on Windows.
func uname() (string, string) {
	v := windows.RtlGetVersion()
	return "Windows NT", strconv.Itoa(int(v.MajorVersion)) + "." + strconv.Itoa(int(v.MinorVersion))
}
