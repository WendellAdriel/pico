package install

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// createJunction makes junction a directory junction to target, writing the mount point reparse data
// directly as mklink /J does.
func createJunction(target, junction string) error {
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		return errors.New("Cannot junction to " + target + " as it is not a directory.")
	}
	absolute, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(junction), 0o777); err != nil {
		return err
	}
	if err := os.Mkdir(junction, 0o777); err != nil {
		return err
	}
	if err := setMountPoint(junction, absolute); err != nil {
		_ = os.Remove(junction)
		return err
	}
	return nil
}

func setMountPoint(junction, target string) error {
	name, err := windows.UTF16PtrFromString(junction)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	data := mountPointData(target)
	var returned uint32
	return windows.DeviceIoControl(handle, windows.FSCTL_SET_REPARSE_POINT, &data[0], uint32(len(data)), nil, 0, &returned, nil)
}

// mountPointData is a REPARSE_DATA_BUFFER for a mount point: the NT path, then the printable path.
func mountPointData(target string) []byte {
	substitute := utf16.Encode([]rune(`\??\` + target))
	printable := utf16.Encode([]rune(target))
	paths := make([]uint16, 0, len(substitute)+len(printable)+2)
	paths = append(append(append(paths, substitute...), 0), printable...)
	paths = append(paths, 0)
	data := make([]byte, 16+2*len(paths))
	binary.LittleEndian.PutUint32(data[0:], windows.IO_REPARSE_TAG_MOUNT_POINT)
	binary.LittleEndian.PutUint16(data[4:], uint16(8+2*len(paths)))
	binary.LittleEndian.PutUint16(data[8:], 0)
	binary.LittleEndian.PutUint16(data[10:], uint16(2*len(substitute)))
	binary.LittleEndian.PutUint16(data[12:], uint16(2*(len(substitute)+1)))
	binary.LittleEndian.PutUint16(data[14:], uint16(2*len(printable)))
	for i, unit := range paths {
		binary.LittleEndian.PutUint16(data[16+2*i:], unit)
	}
	return data
}

// isJunction reports a directory mount point, as Composer's Filesystem::isJunction.
func isJunction(path string) bool {
	name, err := windows.UTF16PtrFromString(filepath.Clean(path))
	if err != nil {
		return false
	}
	var data windows.Win32finddata
	handle, err := windows.FindFirstFile(name, &data)
	if err != nil {
		return false
	}
	_ = windows.FindClose(handle)
	return data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 && data.Reserved0 == windows.IO_REPARSE_TAG_MOUNT_POINT
}

// removeJunction unlinks the junction and leaves its target alone.
func removeJunction(path string) error {
	name, err := windows.UTF16PtrFromString(filepath.Clean(path))
	if err != nil {
		return err
	}
	return windows.RemoveDirectory(name)
}
