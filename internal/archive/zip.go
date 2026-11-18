package archive

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
)

// maxLinkTarget bounds how much of a zip symlink entry is read as its target.
const maxLinkTarget = 4096

// ValidateZip is ZipDownloader::validateDownloadedFile: a download without the end of central directory
// record in its last 22 + 65535 bytes was cut short.
func ValidateZip(pkg, file string) error {
	info, err := os.Stat(file)
	if err != nil {
		return nil
	}
	size := info.Size()
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	tail := make([]byte, min(size, 22+65535))
	if _, err := f.ReadAt(tail, size-int64(len(tail))); err != nil {
		return nil
	}
	if !bytes.Contains(tail, []byte("PK\x05\x06")) {
		return fmt.Errorf("The downloaded archive for %s is truncated or corrupt, zip end of central directory not found (file size: %d bytes)", pkg, size)
	}
	return nil
}

// openZip opens a zip dist and runs the checks that come before any entry is read.
func openZip(r Request) (*zip.ReadCloser, error) {
	info, err := os.Stat(r.File)
	if err != nil || info.Size() == 0 {
		return nil, fmt.Errorf("'%s' is a corrupted zip archive (0 bytes), try again.", r.File)
	}
	reader, err := zip.OpenReader(r.File)
	// Go flags non-local names with ErrInsecurePath but still opens the archive; tree.clean rejects them.
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		if errors.Is(err, zip.ErrFormat) {
			return nil, fmt.Errorf("'%s' is not a zip archive.", r.File)
		}
		return nil, fmt.Errorf("'%s' is not a valid zip archive, got error code: %w", r.File, err)
	}
	if err := checkZipBomb(r.Package, reader.File, info.Size()); err != nil {
		_ = reader.Close()
		return nil, err
	}
	return reader, nil
}

func corruptZip(pkg string, err error) error {
	return fmt.Errorf("There was an error extracting the ZIP file for \"%s\", it is either corrupted or using an invalid format.\n%w", pkg, err)
}

func extractZip(r Request, t *tree) error {
	reader, err := openZip(r)
	if err != nil {
		return err
	}
	defer func() { _ = reader.Close() }()
	if plan, dirs, ok := t.planZip(reader.File); ok {
		if err := t.writeZip(plan, dirs); err != nil {
			return corruptZip(r.Package, err)
		}
		return nil
	}
	for _, f := range reader.File {
		if err := extractZipEntry(f, t); err != nil {
			var unsafe *UnsafeEntryError
			if errors.As(err, &unsafe) || errors.Is(err, ErrLimit) {
				return err
			}
			return corruptZip(r.Package, err)
		}
	}
	return nil
}

// checkZipBomb is ZipDownloader's ratio check without its random sampling: when any entry expands more
// than 200 times, the whole archive fails if it expands more than 100 times and past 50 MiB.
func checkZipBomb(pkg string, files []*zip.File, archiveSize int64) error {
	suspicious := false
	var total uint64
	for _, f := range files {
		total += f.UncompressedSize64
		if f.UncompressedSize64 > f.CompressedSize64*200 {
			suspicious = true
		}
	}
	if suspicious && total > uint64(max(archiveSize, 0))*100 && total > 50*1024*1024 { // #nosec G115 -- not negative.
		return fmt.Errorf("Invalid zip file for \"%s\" with compression ratio >99%% (possible zip bomb)", pkg)
	}
	return nil
}

func extractZipEntry(f *zip.File, t *tree) error {
	mode := f.Mode()
	if mode.IsDir() {
		return t.dir(f.Name)
	}
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()
	if mode&fs.ModeSymlink != 0 {
		target, err := io.ReadAll(io.LimitReader(rc, maxLinkTarget+1))
		if err != nil {
			return err
		}
		if len(target) > maxLinkTarget {
			return &UnsafeEntryError{f.Name, "the symlink target is too long"}
		}
		return t.symlink(f.Name, string(target))
	}
	return t.file(f.Name, mode, rc)
}
