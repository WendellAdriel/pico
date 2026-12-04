package patches

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

var remoteURL = lazyregexp.New(`^[hH][tT][tT][pP][sS]?://`)

// fetcher finds patch files: local ones in place, remote ones in the patches cache or from the network.
type fetcher struct {
	ctx  context.Context
	out  Output
	http *transport.Downloader
	// dir is the project directory, which relative patch paths start from.
	dir string
	// cacheDir is <cache-dir>/patches, where downloaded patches are kept by checksum.
	cacheDir string
	// offline leaves a remote patch's unknown checksum unknown instead of downloading it.
	offline bool
}

// cached reports whether a patch applies without the network: a local file, or a cached remote one.
func (f *fetcher) cached(p *Patch) bool {
	if f.localFile(p.URL) != "" {
		return true
	}
	return p.SHA256 != "" && fsutil.IsFile(filepath.Join(f.cacheDir, p.SHA256+".patch"))
}

// localFile is the path of a patch that is not downloaded, or "" for a remote one.
func (f *fetcher) localFile(url string) string {
	if remoteURL.MatchString(url) {
		return ""
	}
	path := url
	if len(path) >= 7 && strings.EqualFold(path[:7], "file://") {
		path = path[7:]
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(f.dir, path)
	}
	return path
}

// checksum learns a patch's SHA-256 without applying it: a local file is hashed, a remote one fetched.
func (f *fetcher) checksum(p *Patch) error {
	if path := f.localFile(p.URL); path != "" {
		sum, err := fileSHA256(path)
		if err != nil {
			return fmt.Errorf("The patch %s for %s cannot be read: %w", p.URL, p.Package, err)
		}
		if p.SHA256 != "" && sum != p.SHA256 {
			return hashMismatch(p.URL, sum, p.SHA256)
		}
		p.SHA256 = sum
		return nil
	}
	if f.offline && !f.cached(p) {
		return nil
	}
	return f.fetch(p)
}

// fetch sets the file a patch applies from, checking it against the patch's checksum. Unlike the plugin,
// a local patch is always read in place, so an edited file is never replaced by a cached copy.
func (f *fetcher) fetch(p *Patch) error {
	if path := f.localFile(p.URL); path != "" {
		if err := f.checksum(p); err != nil {
			return err
		}
		p.localPath = path
		return nil
	}
	if p.SHA256 != "" {
		cached := filepath.Join(f.cacheDir, p.SHA256+".patch")
		if _, err := os.Stat(cached); err == nil {
			f.out.WriteAt(ui.Verbose, "      - Found cached patch at <info>"+cached+"</info>")
			p.localPath = cached
			return nil
		}
	}
	if err := os.MkdirAll(f.cacheDir, 0o777); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(f.cacheDir, "download-")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(name)
	if _, err := f.http.Copy(f.ctx, p.URL, name, transport.Options{}); err != nil {
		return err
	}
	sum, err := fileSHA256(name)
	if err != nil {
		return err
	}
	if p.SHA256 != "" && sum != p.SHA256 {
		_ = os.Remove(name)
		return hashMismatch(p.URL, sum, p.SHA256)
	}
	p.SHA256 = sum
	cached := filepath.Join(f.cacheDir, sum+".patch")
	if err := os.Rename(name, cached); err != nil {
		_ = os.Remove(name)
		return err
	}
	p.localPath = cached
	return nil
}

// hashMismatch is the plugin's HashMismatchException.
func hashMismatch(url, got, expected string) error {
	return fmt.Errorf("Hash mismatch for patch downloaded from %s. Got %s; expected %s", url, got, expected)
}

func fileSHA256(path string) (string, error) {
	file, err := os.Open(path) // #nosec G304 -- a patch file the project names.
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
