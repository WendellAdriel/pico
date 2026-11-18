// Package download fetches package archives as Composer's FileDownloader and DownloadManager do: the
// files cache with its keys and checksum checks, retries, dist mirrors, and the choice between source
// and dist installs.
package download

import (
	"context"
	"crypto/sha1" // #nosec G505 -- Composer's cache keys and dist.shasum are SHA-1.
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/WendellAdriel/pico/internal/archive"
	"github.com/WendellAdriel/pico/internal/cache"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpurl"
	"github.com/WendellAdriel/pico/internal/store"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Output receives download messages.
type Output interface {
	WriteErrorAt(v ui.Verbosity, message string)
}

// Dist is what a dist download needs from a package.
type Dist struct {
	Name          string
	PrettyVersion string
	Type          string
	// URL is the package's own dist URL; URLs is getDistUrls, mirrors included, in download order.
	URL       string
	URLs      []string
	Reference string
	Shasum    string
	// Options are the package's transport options.
	Options transport.Options
}

// Downloader is FileDownloader::download.
type Downloader struct {
	HTTP *transport.Downloader
	// Cache is the files cache, nil when cache-files-ttl is not positive.
	Cache         *cache.Cache
	Out           Output
	GitHubDomains []string
	GitLabDomains []string
	// Sleep waits between retries, time.Sleep when nil.
	Sleep func(time.Duration)
	// Inspect, when set, sees chosen files of each zip dist as it is unpacked into the store.
	Inspect store.Inspector

	// sizes is FileDownloader::$downloadMetadata: the size of each package downloaded from the network.
	sizes sync.Map
}

// recordSize notes a network download as Composer's download callback does: the file size, else the
// Content-Length header, else "?".
func (d *Downloader) recordSize(name, fileName string, response *transport.Response) {
	var size any = "?"
	if info, err := os.Stat(fileName); err == nil {
		size = info.Size()
	} else if length, ok := response.Header("Content-Length"); ok {
		size = length
	}
	d.sizes.Store(name, size)
}

// DownloadedSize is the size recordSize noted for a package, if this run downloaded it from the network.
func (d *Downloader) DownloadedSize(name string) (any, bool) {
	return d.sizes.Load(name)
}

func (d *Downloader) sleep(wait time.Duration) {
	if d.Sleep == nil {
		time.Sleep(wait)
		return
	}
	d.Sleep(wait)
}

type candidate struct {
	base, processed, cacheKey string
}

// CacheKey is the files-cache name for a processed dist URL: the package name, a SHA-1 of the URL and
// the dist type. The full URL keeps a third-party repository from filling the cache for Packagist.
func CacheKey(name, processedURL, distType string) string {
	sum := sha1.Sum([]byte(processedURL)) // #nosec G401 -- a cache key, as Composer computes it.
	return name + "/" + hex.EncodeToString(sum[:]) + "." + distType
}

func (d *Downloader) processURL(dist Dist, url string) string {
	if dist.Reference == "" {
		return url
	}
	return transport.UpdateDistReference(d.GitHubDomains, d.GitLabDomains, url, dist.Reference)
}

// Download writes the dist archive to fileName, from the files cache when it holds a copy with the
// expected checksum, otherwise from each URL in turn with Composer's retries. It returns the cache key
// of the URL that worked, which the caller clears when the archive turns out to be corrupt.
func (d *Downloader) Download(ctx context.Context, dist Dist, fileName string) (string, error) {
	if len(dist.URLs) == 0 {
		return "", errors.New("The given package is missing url information")
	}
	urls := make([]candidate, 0, len(dist.URLs))
	for _, url := range dist.URLs {
		processed := d.processURL(dist, url)
		urls = append(urls, candidate{base: url, processed: processed, cacheKey: CacheKey(dist.Name, processed, dist.Type)})
	}
	canonical := origin(d.processURL(dist, dist.URL))
	retries := 3
	for {
		url := urls[0]
		err := d.attempt(ctx, dist, url, canonical, fileName, &retries)
		if err == nil {
			return url.cacheKey, nil
		}
		var verification *verificationError
		if errors.As(err, &verification) {
			return "", verification.err
		}
		_ = os.Remove(fileName)
		var te *transport.TransportError
		isTransport := errors.As(err, &te)
		switch {
		case ctx.Err() != nil:
			return "", err
		case isTransport && te.MaxFileSizeExceeded:
			return "", err
		case isTransport && te.StatusCode == 499:
			// The network is disabled, so no retry or mirror can help.
			return "", err
		case isTransport && te.StatusCode != 0 && (te.StatusCode < 500 || te.StatusCode > 504):
			retries = 0
		}
		if retries > 0 {
			d.sleep(500 * time.Millisecond)
			retries--
			continue
		}
		urls = urls[1:]
		if len(urls) == 0 {
			return "", err
		}
		code := 0
		if isTransport {
			code = te.StatusCode
		}
		d.Out.WriteErrorAt(ui.Normal, "    Failed downloading "+dist.Name+", trying the next URL ("+strconv.Itoa(code)+": "+err.Error()+")")
		retries = 3
		d.sleep(100 * time.Millisecond)
	}
}

// verificationError is a failure after a complete download, which Composer never retries.
type verificationError struct{ err error }

func (e *verificationError) Error() string { return e.err.Error() }

func (d *Downloader) attempt(ctx context.Context, dist Dist, url candidate, canonical, fileName string, retries *int) error {
	if d.Cache != nil && (dist.Shasum == "" || d.cacheSHA1(url.cacheKey) == dist.Shasum) && d.Cache.CopyTo(url.cacheKey, fileName) {
		d.Out.WriteErrorAt(ui.VeryVerbose, "  - Loading <info>"+dist.Name+"</info> (<comment>"+dist.PrettyVersion+"</comment>) from cache")
	} else {
		d.emit(ui.Event{Kind: ui.EventDownloading, Text: "  - Downloading <info>" + dist.Name + "</info> (<comment>" + dist.PrettyVersion + "</comment>)",
			Row: ui.PackageRow{Action: ui.ActionInstall, Name: dist.Name, To: dist.PrettyVersion}})
		opts := dist.Options
		// Repository headers may carry credentials, so a mirror on another origin never gets them.
		if canonical == "" || origin(url.processed) != canonical {
			opts.Headers = nil
		}
		response, err := d.HTTP.Copy(ctx, url.processed, fileName, opts)
		if err != nil {
			return err
		}
		d.recordSize(dist.Name, fileName, response)
		if err := d.validate(dist, fileName); err != nil {
			if !httpURL.MatchString(url.processed) {
				*retries = 0
			} else if *retries > 0 {
				ui.Report(d.Out, ui.Normal, ui.Warning("    <warning>"+err.Error()+", retrying</warning>", "Download failed, retrying", ui.Escape(err.Error())))
			}
			return err
		}
		if d.Cache != nil && !d.Cache.ReadOnly() {
			d.Cache.CopyFrom(url.cacheKey, fileName)
		}
	}
	if _, err := os.Stat(fileName); err != nil {
		return &verificationError{fmt.Errorf("%s could not be saved to %s, make sure the directory is writable and you have internet connectivity", transport.Sanitize(url.base), fileName)}
	}
	if dist.Shasum != "" {
		sum, err := fileSHA1(fileName)
		if err != nil {
			return &verificationError{err}
		}
		if sum != dist.Shasum {
			return &verificationError{fmt.Errorf("The checksum verification of the file failed (downloaded from %s)", transport.Sanitize(url.base))}
		}
	}
	return nil
}

func (d *Downloader) cacheSHA1(key string) string {
	sum, _ := d.Cache.SHA1(key)
	return sum
}

// validate is validateDownloadedFile, which only ZipDownloader overrides.
func (d *Downloader) validate(dist Dist, fileName string) error {
	if dist.Type != "zip" {
		return nil
	}
	if err := archive.ValidateZip(dist.Name, fileName); err != nil {
		return &transport.TransportError{Message: err.Error()}
	}
	return nil
}

var httpURL = lazyregexp.New(`^[hH][tT][tT][pP][sS]?://`)

func fileSHA1(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha1.New() // #nosec G401 -- dist.shasum is SHA-1.
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// origin is scheme://host:port with default ports filled in, or "" when the URL has no host.
func origin(rawURL string) string {
	u := phpurl.Parse(rawURL)
	if u == nil || u.Host == nil {
		return ""
	}
	scheme := ""
	if u.Scheme != nil {
		scheme = strings.ToLower(*u.Scheme)
	}
	host := strings.ToLower(*u.Host)
	port := ""
	if u.HasPort {
		port = strconv.Itoa(u.Port)
	} else if p, ok := map[string]string{"http": "80", "https": "443", "ftp": "21", "ftps": "990"}[scheme]; ok {
		port = p
	}
	if port == "" {
		return scheme + "://" + host
	}
	return scheme + "://" + host + ":" + port
}

// emit reports an event when Out draws events, or prints its Composer line.
func (d *Downloader) emit(e ui.Event) {
	if emitter, ok := d.Out.(interface{ Emit(e ui.Event) }); ok {
		emitter.Emit(e)
		return
	}
	d.Out.WriteErrorAt(ui.Normal, e.Text)
}
