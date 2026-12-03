package archive

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"

	"github.com/dsnet/compress/bzip2"
)

// Formats are the formats Composer's archive command writes.
var Formats = []string{"tar", "tar.gz", "tar.bz2", "zip"}

// emptyTar is what PharArchiver writes for a tar with no entries: ten null blocks.
const emptyTar = 10240

// Write creates target in format from the paths under sources that ArchivableFilesFinder kept, as
// PharArchiver and ZipArchiver do: files with their content and permissions (a link's target content),
// and empty directories. It returns the number of files written.
func Write(target, format, sources string, paths []string) (int, error) {
	// The archive gets the mode a new file gets, as PHP writes it, not CreateTemp's 0600.
	var out *os.File
	var err error
	for range 10000 {
		name := filepath.Join(filepath.Dir(target), fmt.Sprintf(".pico-archive-%d", rand.Int64()))              // #nosec G404 -- a temporary name.
		if out, err = os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o666); !errors.Is(err, fs.ErrExist) { // #nosec G302 G304 -- the user's umask applies, as for PHP.
			break
		}
	}
	if err != nil {
		return 0, err
	}
	defer func() { _ = os.Remove(out.Name()) }()
	files, err := write(out, format, sources, paths)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return 0, err
	}
	return files, os.Rename(out.Name(), target)
}

func write(w io.Writer, format, sources string, paths []string) (int, error) {
	switch format {
	case "zip":
		return writeKeptZip(w, sources, paths)
	case "tar":
		return writeKeptTar(w, sources, paths)
	case "tar.gz":
		gz := gzip.NewWriter(w)
		files, err := writeKeptTar(gz, sources, paths)
		if closeErr := gz.Close(); err == nil {
			err = closeErr
		}
		return files, err
	case "tar.bz2":
		bz, err := bzip2.NewWriter(w, &bzip2.WriterConfig{Level: bzip2.DefaultCompression})
		if err != nil {
			return 0, err
		}
		files, err := writeKeptTar(bz, sources, paths)
		if closeErr := bz.Close(); err == nil {
			err = closeErr
		}
		return files, err
	}
	return 0, fmt.Errorf("No archiver found to support %s format", format)
}

// keptEntry is one kept path: a file to add, or an empty directory.
type keptEntry struct {
	name string
	path string
	info os.FileInfo
}

func keptEntries(sources string, paths []string) ([]keptEntry, []keptEntry, error) {
	var files, dirs []keptEntry
	for _, rel := range paths {
		path := filepath.Join(sources, rel)
		info, err := os.Stat(path) // a link archives its target, as Phar and ZipArchive read through it
		if err != nil {
			return nil, nil, err
		}
		e := keptEntry{name: filepath.ToSlash(rel), path: path, info: info}
		if info.IsDir() {
			dirs = append(dirs, e)
		} else {
			files = append(files, e)
		}
	}
	return files, dirs, nil
}

// writeKeptTar adds the files first and the empty directories after them, as buildFromIterator and
// addEmptyDir do.
func writeKeptTar(w io.Writer, sources string, paths []string) (int, error) {
	files, dirs, err := keptEntries(sources, paths)
	if err != nil {
		return 0, err
	}
	if len(files)+len(dirs) == 0 {
		_, err := w.Write(make([]byte, emptyTar))
		return 0, err
	}
	tw := tar.NewWriter(w)
	for _, f := range files {
		header := &tar.Header{Typeflag: tar.TypeReg, Name: f.name, Mode: int64(f.info.Mode().Perm()), Size: f.info.Size(), ModTime: f.info.ModTime()}
		if err := tw.WriteHeader(header); err != nil {
			return 0, err
		}
		if err := copyInto(tw, f.path); err != nil {
			return 0, err
		}
	}
	for _, d := range dirs {
		header := &tar.Header{Typeflag: tar.TypeDir, Name: strings.TrimSuffix(d.name, "/") + "/", Mode: 0o777, ModTime: d.info.ModTime()}
		if err := tw.WriteHeader(header); err != nil {
			return 0, err
		}
	}
	return len(files), tw.Close()
}

// writeKeptZip adds the entries in the finder's order with Unix permissions, as ZipArchiver does.
func writeKeptZip(w io.Writer, sources string, paths []string) (int, error) {
	zw := zip.NewWriter(w)
	count := 0
	for _, rel := range paths {
		path := filepath.Join(sources, rel)
		info, err := os.Stat(path)
		if err != nil {
			return 0, err
		}
		name := filepath.ToSlash(rel)
		header := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: info.ModTime()}
		header.SetMode(info.Mode())
		if info.IsDir() {
			header.Name, header.Method = strings.TrimSuffix(name, "/")+"/", zip.Store
			if _, err := zw.CreateHeader(header); err != nil {
				return 0, err
			}
			continue
		}
		out, err := zw.CreateHeader(header)
		if err != nil {
			return 0, err
		}
		if err := copyInto(out, path); err != nil {
			return 0, err
		}
		count++
	}
	return count, zw.Close()
}

func copyInto(w io.Writer, path string) error {
	f, err := os.Open(path) // #nosec G304 -- a file the archive finder kept under the sources.
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = io.Copy(w, f)
	return err
}
