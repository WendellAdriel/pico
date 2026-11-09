//go:build windows

package benchmarks

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

type fileID struct{ device, inode uint64 }

// fileStandardInfo is FILE_STANDARD_INFO, which x/sys/windows does not define.
type fileStandardInfo struct {
	AllocationSize int64
	EndOfFile      int64
	NumberOfLinks  uint32
	DeletePending  bool
	Directory      bool
}

// maxRSSKB is not available on Windows: the process handle is closed once Wait returns.
func maxRSSKB(*os.ProcessState) int64 { return 0 }

// allocation reads a file's allocated size and its volume and file index, so hard links count once.
// Directories and links count as zero bytes.
func allocation(path string, info os.FileInfo) (fileID, int64, error) {
	if !info.Mode().IsRegular() {
		return fileID{}, 0, nil
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return fileID{}, 0, err
	}
	handle, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return fileID{}, 0, err
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	var by windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &by); err != nil {
		return fileID{}, 0, err
	}
	var standard fileStandardInfo
	if err := windows.GetFileInformationByHandleEx(handle, windows.FileStandardInfo, (*byte)(unsafe.Pointer(&standard)), uint32(unsafe.Sizeof(standard))); err != nil {
		return fileID{}, 0, err
	}
	id := fileID{device: uint64(by.VolumeSerialNumber), inode: uint64(by.FileIndexHigh)<<32 | uint64(by.FileIndexLow)}
	return id, standard.AllocationSize, nil
}
