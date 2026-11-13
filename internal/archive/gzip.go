package archive

import (
	"compress/gzip"
	"fmt"
	"os"
	"strings"

	"github.com/WendellAdriel/pico/internal/phpurl"
)

// extractGzip is GzipDownloader: one file, named after the dist URL's file name without its extension.
func extractGzip(r Request, t *tree) error {
	name := gzipTarget(r.DistURL)
	if name == "" {
		return fmt.Errorf("cannot name the file decompressed from %q", r.DistURL)
	}
	f, err := os.Open(r.File)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	stream, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("%s: %w", r.File, err)
	}
	return t.file(name, 0o644, stream)
}

// copySingleFile is FileDownloader::install: the download itself, named after the dist URL's file name.
func copySingleFile(r Request, t *tree) error {
	name := distBasename(r.DistURL)
	if name == "" {
		return fmt.Errorf("cannot name the file downloaded from %q", r.DistURL)
	}
	f, err := os.Open(r.File)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return t.file(name, 0o644, f)
}

// gzipTarget is pathinfo(parse_url(strtr($url, '\\', '/'), PHP_URL_PATH), PATHINFO_FILENAME).
func gzipTarget(url string) string {
	base := distBasename(url)
	if i := strings.LastIndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	return base
}

// distBasename is the PATHINFO_BASENAME of the dist URL's path.
func distBasename(url string) string {
	parsed := phpurl.Parse(strings.ReplaceAll(url, `\`, "/"))
	if parsed == nil || parsed.Path == nil {
		return ""
	}
	base := strings.TrimRight(*parsed.Path, "/")
	if i := strings.LastIndexByte(base, '/'); i >= 0 {
		base = base[i+1:]
	}
	return base
}
