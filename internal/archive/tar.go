package archive

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
)

// extractTar follows PharData::extractTo, which TarDownloader uses: plain, gzip and bzip2 tars, with
// every symlink or hardlink written as an empty file. Modes become 0644 or 0755, as for every archive.
func extractTar(file string, t *tree) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	stream, err := decompress(bufio.NewReader(f))
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	reader := tar.NewReader(stream)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		if isPharInternal(header.Name) {
			continue
		}
		mode := fs.FileMode(header.Mode & 0o777) // #nosec G115 -- masked to the permission bits.
		switch header.Typeflag {
		case tar.TypeDir:
			err = t.dir(header.Name)
		case tar.TypeReg:
			err = t.file(header.Name, mode, reader)
		case tar.TypeSymlink, tar.TypeLink:
			err = t.file(header.Name, mode, strings.NewReader(""))
		}
		if err != nil {
			return err
		}
	}
}

// decompress picks the stream by its magic bytes, as phar does.
func decompress(r *bufio.Reader) (io.Reader, error) {
	magic, _ := r.Peek(3)
	switch {
	case bytes.HasPrefix(magic, []byte{0x1f, 0x8b}):
		return gzip.NewReader(r)
	case bytes.HasPrefix(magic, []byte("BZh")):
		return bzip2.NewReader(r), nil
	}
	return r, nil
}
