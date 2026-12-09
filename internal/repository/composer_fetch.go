package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

func (r *Composer) getJSON(url string) (*phpjson.Array, error) {
	resp, err := r.dl.Get(r.ctx, url, r.options)
	if err != nil {
		return nil, err
	}
	data, err := resp.DecodeJSON()
	if err != nil {
		return nil, err
	}
	r.dl.OutputWarnings(r.url, data)
	return asArray(data), nil
}

func (r *Composer) getJSONAllow404(url string) (*phpjson.Array, error) {
	data, err := r.getJSON(url)
	if transport.StatusCode(err) == 404 {
		return nil, nil
	}
	return data, err
}

// fetchFile downloads a metadata file, checks its hash when one is known, and caches it. When the
// download fails, a cached copy is used and the repository is marked as out of date.
func (r *Composer) fetchFile(filename, cacheKey, hash string, storeLastModified bool) (*phpjson.Array, error) {
	if filename == "" {
		return nil, errors.New("$filename should not be an empty string")
	}
	if pos := strings.IndexByte(filename, '$'); pos > 0 && httpScheme.MatchString(filename) {
		filename = filename[:pos] + "%24" + filename[pos+1:]
	}
	for retries := 3; retries > 0; retries-- {
		// A plugin's URL carries over to the retries, as Composer reassigns $filename.
		var opts transport.Options
		var err error
		if filename, opts, err = r.preFileDownload(filename, r.options); err != nil {
			return nil, err
		}
		resp, err := r.dl.Get(r.ctx, filename, opts)
		if err == nil && hash != "" {
			sum := sha256.Sum256(resp.Body)
			if hex.EncodeToString(sum[:]) != hash {
				if r.allowSSLDowngrade {
					r.url = strings.ReplaceAll(r.url, "http://", "https://")
					r.baseURL = strings.ReplaceAll(r.baseURL, "http://", "https://")
					filename = strings.ReplaceAll(filename, "http://", "https://")
				}
				if retries > 1 {
					sleep(r.ctx, 100*time.Millisecond)
					continue
				}
				return nil, &SecurityError{Message: "The contents of " + transport.Sanitize(filename) + " do not match its signature. This could indicate a man-in-the-middle attack or e.g. antivirus software corrupting files. Try running composer again and report this if you think it is a mistake."}
			}
		}
		var checksum *string
		if hash != "" {
			checksum = &hash
		}
		if err == nil {
			err = r.postFileDownload(filename, checksum, resp)
		}
		var data any
		if err == nil {
			data, err = resp.DecodeJSON()
		}
		if err == nil {
			r.dl.OutputWarnings(r.url, data)
			result := asArray(data)
			if cacheKey != "" && !r.cache.ReadOnly() {
				body := string(resp.Body)
				if storeLastModified {
					if lastModified, ok := resp.Header("last-modified"); ok {
						result.SetString("last-modified", lastModified)
						body = phpjson.MustEncode(result, 0)
					}
				}
				r.cache.Write(cacheKey, []byte(body))
			}
			return result, nil
		}
		if transport.StatusCode(err) == 404 || isSecurityError(err) {
			return nil, err
		}
		if cacheKey != "" {
			if contents, ok := r.cache.Read(cacheKey); ok && len(contents) > 0 && string(contents) != "0" {
				r.markDegraded(err)
				parsed, perr := jsonfile.ParseJSON(string(contents), filepath.ToSlash(r.cache.Root()+cacheKey))
				if perr != nil {
					return nil, perr
				}
				return asArray(parsed), nil
			}
		}
		return nil, err
	}
	return nil, errors.New("ComposerRepository: Undefined $data. Please report at https://github.com/composer/composer/issues/new.")
}

func isSecurityError(err error) bool {
	var repo *SecurityError
	var tls *transport.SecurityError
	return errors.As(err, &repo) || errors.As(err, &tls)
}

func (r *Composer) markDegraded(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.degradedMode {
		r.warn(ui.Warning("<warning>"+transport.Sanitize(r.url)+" could not be fully loaded ("+err.Error()+"), package information was loaded from the local cache and may be out of date</warning>",
			ui.Escape(transport.Sanitize(r.url)+" didn't fully load"), "Pico used cached package data, which may be out of date.", ui.Escape(err.Error())))
	}
	r.degradedMode = true
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// fetchFileIfLastModified asks for a file only if it changed since the cached copy. It reports fresh
// when the cached copy is still current, including when the request fails.
func (r *Composer) fetchFileIfLastModified(filename, cacheKey, lastModified string) (bool, *phpjson.Array, error) {
	if filename == "" {
		return false, nil, errors.New("$filename should not be an empty string")
	}
	filename, opts, err := r.preFileDownload(filename, r.options)
	if err != nil {
		return false, nil, err
	}
	resp, err := r.dl.Get(r.ctx, filename, opts.WithHeader("If-Modified-Since: "+lastModified))
	if err == nil && len(resp.Body) == 0 && resp.StatusCode == 304 {
		return true, nil, nil
	}
	if err == nil {
		err = r.postFileDownload(filename, nil, resp)
	}
	var data any
	if err == nil {
		data, err = resp.DecodeJSON()
	}
	if err != nil {
		if transport.StatusCode(err) == 404 || isSecurityError(err) {
			return false, nil, err
		}
		r.markDegraded(err)
		return true, nil, nil
	}
	r.dl.OutputWarnings(r.url, data)
	result := asArray(data)
	body := string(resp.Body)
	if modified, ok := resp.Header("last-modified"); ok {
		result.SetString("last-modified", modified)
		body = phpjson.MustEncode(result, 0)
	}
	if !r.cache.ReadOnly() {
		r.cache.Write(cacheKey, []byte(body))
	}
	return false, result, nil
}

type fetchResult struct {
	fresh bool
	data  *phpjson.Array
}

// asyncFetchFile fetches a v2 metadata file. A 404 counts as a package the repository does not have,
// and is remembered for the rest of the run.
func (r *Composer) asyncFetchFile(filename, cacheKey, lastModified string) (fetchResult, error) {
	if filename == "" {
		return fetchResult{}, errors.New("$filename should not be an empty string")
	}
	r.mu.Lock()
	notFound, fresh := r.packagesNotFound[filename], r.freshMetadata[filename]
	r.mu.Unlock()
	if notFound {
		return fetchResult{data: phpjson.Pair("packages", phpjson.NewArray())}, nil
	}
	if fresh && lastModified != "" {
		return fetchResult{fresh: true}, nil
	}
	filename, opts, err := r.preFileDownload(filename, r.options)
	if err != nil {
		return fetchResult{}, err
	}
	if lastModified != "" {
		opts = opts.WithHeader("If-Modified-Since: " + lastModified)
	}
	resp, err := r.dl.Get(r.ctx, filename, opts)
	if err == nil {
		return r.acceptMetadata(filename, cacheKey, resp)
	}
	if transport.StatusCode(err) == 404 {
		r.remember(r.packagesNotFound, filename)
		return fetchResult{}, nil
	}
	r.markDegraded(err)
	if lastModified != "" {
		return r.acceptMetadata(filename, cacheKey, &transport.Response{URL: r.url, StatusCode: 304})
	}
	if transport.StatusCode(err) == 499 {
		return r.acceptMetadata(filename, cacheKey, &transport.Response{URL: r.url, StatusCode: 404})
	}
	return fetchResult{}, err
}

func (r *Composer) remember(set map[string]bool, filename string) {
	r.mu.Lock()
	set[filename] = true
	r.mu.Unlock()
}

func (r *Composer) acceptMetadata(filename, cacheKey string, resp *transport.Response) (fetchResult, error) {
	if resp.StatusCode == 404 {
		r.remember(r.packagesNotFound, filename)
		return fetchResult{data: phpjson.Pair("packages", phpjson.NewArray())}, nil
	}
	if len(resp.Body) == 0 && resp.StatusCode == 304 {
		r.remember(r.freshMetadata, filename)
		return fetchResult{fresh: true}, nil
	}
	decoded, err := resp.DecodeJSON()
	if err != nil {
		return fetchResult{}, err
	}
	r.dl.OutputWarnings(r.url, decoded)
	data := asArray(decoded)
	body := string(resp.Body)
	if modified, ok := resp.Header("last-modified"); ok {
		data.SetString("last-modified", modified)
		body = phpjson.MustEncode(data, phpjson.UnescapedSlashes|phpjson.UnescapedUnicode)
	}
	if !r.cache.ReadOnly() {
		r.cache.Write(cacheKey, []byte(body))
	}
	r.remember(r.freshMetadata, filename)
	return fetchResult{data: data}, nil
}

// preFileDownload lets plugins change a metadata URL and its transport options before the request.
func (r *Composer) preFileDownload(filename string, opts transport.Options) (string, transport.Options, error) {
	events := r.fileEvents()
	if events == nil {
		return filename, opts, nil
	}
	url, options, err := events.PreFileDownload(r, filename)
	if err != nil || options == nil {
		return url, opts, err
	}
	return url, transport.OptionsFrom(options), nil
}

// postFileDownload shows plugins a metadata response before Pico decodes it.
func (r *Composer) postFileDownload(filename string, checksum *string, resp *transport.Response) error {
	events := r.fileEvents()
	if events == nil {
		return nil
	}
	return events.PostFileDownload(r, filename, checksum, resp)
}

func (r *Composer) fileEvents() FileEvents {
	if r.events == nil {
		return nil
	}
	return r.events()
}
