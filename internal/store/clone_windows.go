package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// duplicateExtentsData is DUPLICATE_EXTENTS_DATA from winioctl.h.
type duplicateExtentsData struct {
	FileHandle       windows.Handle
	SourceFileOffset int64
	TargetFileOffset int64
	ByteCount        int64
}

// integrityInformation is FSCTL_GET_INTEGRITY_INFORMATION_BUFFER; its first three fields are the SET buffer.
type integrityInformation struct {
	ChecksumAlgorithm        uint16
	Reserved                 uint16
	Flags                    uint32
	ChecksumChunkSizeInBytes uint32
	ClusterSizeInBytes       uint32
}

// cloneFile uses FSCTL_DUPLICATE_EXTENTS_TO_FILE (ReFS block cloning), following the reflink-copy crate:
// copy the source's integrity settings, size the target to the source, keep it sparse while cloning, and
// clone whole clusters, the last one reaching past the end of the file.
func cloneFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_RDWR|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if err := duplicateExtents(in, out, info.Size()); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}

func duplicateExtents(in, out *os.File, size int64) error {
	source, target := windows.Handle(in.Fd()), windows.Handle(out.Fd())
	var integrity integrityInformation
	if err := ioctl(source, windows.FSCTL_GET_INTEGRITY_INFORMATION, nil, 0, (*byte)(unsafe.Pointer(&integrity)), uint32(unsafe.Sizeof(integrity))); err != nil {
		return unsupported(err)
	}
	cluster := int64(integrity.ClusterSizeInBytes)
	if cluster == 0 {
		return fmt.Errorf("%w: volume reports no cluster size", ErrCloneUnsupported)
	}
	// reflink-copy ignores a failure here too; the clone may still work.
	_ = ioctl(target, windows.FSCTL_SET_INTEGRITY_INFORMATION, (*byte)(unsafe.Pointer(&integrity)), 8, nil, 0)

	var attributes windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(source, &attributes); err != nil {
		return err
	}
	if err := ioctl(target, windows.FSCTL_SET_SPARSE, nil, 0, nil, 0); err != nil {
		return err
	}
	if err := out.Truncate(size); err != nil {
		return err
	}

	total := (size + cluster - 1) / cluster * cluster
	// One request may not exceed 4 GiB, so larger files are cloned in cluster-aligned chunks.
	chunk := int64(4<<30) - cluster
	for offset := int64(0); offset < total; offset += chunk {
		data := duplicateExtentsData{FileHandle: source, SourceFileOffset: offset, TargetFileOffset: offset, ByteCount: min(chunk, total-offset)}
		if err := ioctl(target, windows.FSCTL_DUPLICATE_EXTENTS_TO_FILE, (*byte)(unsafe.Pointer(&data)), uint32(unsafe.Sizeof(data)), nil, 0); err != nil {
			return unsupported(err)
		}
	}
	if attributes.FileAttributes&windows.FILE_ATTRIBUTE_SPARSE_FILE == 0 {
		notSparse := uint32(0)
		return ioctl(target, windows.FSCTL_SET_SPARSE, (*byte)(unsafe.Pointer(&notSparse)), 4, nil, 0)
	}
	return nil
}

func ioctl(handle windows.Handle, code uint32, in *byte, inSize uint32, out *byte, outSize uint32) error {
	var returned uint32
	return windows.DeviceIoControl(handle, code, in, inSize, out, outSize, &returned, nil)
}

// unsupported marks errors that mean the volume cannot clone, keeping the Windows message.
func unsupported(err error) error {
	if errors.Is(err, windows.ERROR_INVALID_FUNCTION) || errors.Is(err, windows.ERROR_NOT_SUPPORTED) {
		return fmt.Errorf("%w: %v", ErrCloneUnsupported, err)
	}
	return err
}
