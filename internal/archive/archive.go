// Package archive extracts package archives as Composer's archive downloaders do, but into a tree that
// rejects entries escaping the target directory and enforces size limits Composer does not have.
package archive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Limits cap what one archive may write. Composer has none besides max_file_size on the download.
type Limits struct {
	MaxBytes   int64
	MaxEntries int
	MaxPath    int
}

// DefaultLimits are far above any package on Packagist and stop archive bombs (decision 0010).
var DefaultLimits = Limits{MaxBytes: 4 << 30, MaxEntries: 500_000, MaxPath: 4096}

// ErrLimit means the archive would write more than its Limits allow.
var ErrLimit = errors.New("archive exceeds the extraction limits")

// UnsafeEntryError names an entry that would write outside the target directory.
type UnsafeEntryError struct {
	Entry  string
	Reason string
}

func (e *UnsafeEntryError) Card() ui.Card {
	return ui.Card{Tone: ui.ToneError, Title: "Unsafe file in the archive", Body: []string{
		ui.Escape(e.Entry + ": " + e.Reason + "."), "Pico stopped before extracting it.",
	}}
}

func (e *UnsafeEntryError) Error() string {
	return fmt.Sprintf("unsafe archive entry %q: %s", e.Entry, e.Reason)
}

// Request is one archive to extract.
type Request struct {
	// Package is the package name Composer's messages use.
	Package string
	// Type is the dist type: zip, tar, gzip, xz, phar, rar or file.
	Type string
	File string
	// Dir must exist. Extraction writes only below it.
	Dir string
	// DistURL names the file a gzip or file dist becomes.
	DistURL string
	Limits  Limits
}

// Extract writes the archive's entries under r.Dir.
func Extract(ctx context.Context, r Request) error {
	t := newTree(r.Dir, r.Limits)
	var err error
	switch r.Type {
	case "zip":
		err = extractZip(r, t)
	case "tar":
		err = extractTar(r.File, t)
	case "gzip":
		err = extractGzip(r, t)
	case "file":
		err = copySingleFile(r, t)
	case "phar":
		err = extractPhar(r.File, t)
	case "xz":
		err = extractWithTool(ctx, r, t, []string{"tar", "-xJf", r.File, "-C", r.Dir})
	case "rar":
		err = extractWithTool(ctx, r, t, []string{"unrar", "x", "--", r.File, r.Dir + string(filepath.Separator)})
	default:
		return fmt.Errorf("unknown archive type %q", r.Type)
	}
	if err != nil {
		return err
	}
	return t.checkLinks()
}

// metadataName is Platform::METADATA_NAME_REGEX: OS files that do not count as package content.
var metadataName = lazyregexp.New(`^(?:\._.*|\.DS_Store|__MACOSX|\.AppleDouble|\.fseventsd|\.Spotlight-V100|\.Trashes|(?i:thumbs\.db|desktop\.ini))$`)

// ContentRoot is the directory a package's files come from, as ArchiveDownloader::install picks it: the
// only top-level directory when there is one besides OS metadata, otherwise dir itself.
func ContentRoot(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var content []os.DirEntry
	for _, e := range entries {
		if !metadataName.MatchString(e.Name()) {
			content = append(content, e)
		}
	}
	if len(content) != 1 {
		return dir, nil
	}
	only := filepath.Join(dir, content[0].Name())
	// Composer's is_dir would also unwrap a link to a directory. Pico keeps the link, so the store never walks one.
	if info, err := os.Lstat(only); err == nil && info.IsDir() {
		return only, nil
	}
	return dir, nil
}
