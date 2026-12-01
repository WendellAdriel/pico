//go:build windows

package fsutil

import "golang.org/x/sys/windows"

// FreeSpace is disk_free_space: the bytes available to the user on the disk holding path.
func FreeSpace(path string) (uint64, bool) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, false
	}
	var available, total, free uint64
	if err := windows.GetDiskFreeSpaceEx(name, &available, &total, &free); err != nil {
		return 0, false
	}
	return available, true
}
