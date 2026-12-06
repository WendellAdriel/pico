// Package benchmarks measures Composer and Pico on pinned workloads served from a local package mirror.
package benchmarks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Mirror serves Composer v2 metadata, dist archives, and the Symfony Flex index from Dir. Metadata files
// are stored as fetched from Packagist; dist URLs are rewritten to the mirror when served.
type Mirror struct {
	Dir   string
	URL   string
	bytes atomic.Int64
	// rewritten keeps each metadata file after its dist URLs are rewritten, so requests cost what a
	// static file does on Packagist instead of a decode and encode of up to a few megabytes.
	rewritten sync.Map
}

type rewrittenFile struct {
	modTime time.Time
	data    []byte
}

var packageIndex = regexp.MustCompile(`^packages\[[0-9]+\]$`)

var packageName = regexp.MustCompile(`^[a-z0-9_.-]+/[a-z0-9_.-]+(~dev)?$`)

// flexIndexes are the recipe indexes Symfony Flex downloads from GitHub during updates.
var flexIndexes = []string{
	"https://raw.githubusercontent.com/symfony/recipes/flex/main/index.json",
	"https://raw.githubusercontent.com/symfony/recipes-contrib/flex/main/index.json",
}

func (m *Mirror) BytesServed() int64 { return m.bytes.Load() }

func (m *Mirror) ResetBytes() { m.bytes.Store(0) }

func (m *Mirror) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/")
	counted := &countingWriter{ResponseWriter: w, bytes: &m.bytes}
	switch {
	case path == "packages.json":
		_, _ = counted.Write([]byte(`{"packages":[],"metadata-url":"/p2/%package%.json"}`))
	case path == "audit/packages.json":
		// Only the audit scenario's repository advertises advisories, so no other scenario looks them up.
		root, _ := json.Marshal(map[string]any{"packages": []any{}, "metadata-url": "/p2/%package%.json",
			"security-advisories": map[string]any{"metadata": true, "api-url": m.URL + "/audit/api/security-advisories/"}})
		_, _ = counted.Write(root)
	case path == "audit/api/security-advisories/" && r.Method == http.MethodPost:
		m.serveAdvisories(counted, r)
	case strings.HasPrefix(path, "p2/") && strings.HasSuffix(path, ".json"):
		name := strings.TrimSuffix(strings.TrimPrefix(path, "p2/"), ".json")
		if !packageName.MatchString(name) {
			http.NotFound(w, r)
			return
		}
		m.serveFile(counted, r, filepath.Join("p2", filepath.FromSlash(name)+".json"), func(data []byte) []byte { return rewriteDistURLs(data, m.URL) })
	case path == "flex/versions.json" || path == "flex/aliases.json":
		m.serveFile(counted, r, filepath.FromSlash(path), nil)
	case strings.HasPrefix(path, "dists/"):
		rel := filepath.FromSlash(strings.TrimPrefix(path, "dists/"))
		if !filepath.IsLocal(rel) {
			http.NotFound(w, r)
			return
		}
		m.serveFile(counted, r, filepath.Join("dists", rel), nil)
	default:
		http.NotFound(w, r)
	}
}

// serveAdvisories answers the security-advisories API from the snapshot BuildMirror recorded, with the names
// that have advisories, as Packagist does. A name the snapshot lacks is an error, never a clean result.
func (m *Mirror) serveAdvisories(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// http_build_query writes packages[0]=...&packages[1]=...; packages[]= is accepted too.
	var names []string
	for key, values := range r.PostForm {
		if key == "packages[]" || packageIndex.MatchString(key) {
			names = append(names, values...)
		}
	}
	found := map[string]json.RawMessage{}
	for _, name := range names {
		if !packageName.MatchString(name) {
			http.Error(w, "invalid package name "+name, http.StatusBadRequest)
			return
		}
		data, err := os.ReadFile(filepath.Join(m.Dir, "advisories", filepath.FromSlash(name)+".json")) // #nosec G304 G703 -- a name checked against packageName, inside the mirror.
		if err != nil {
			http.Error(w, "no recorded advisories for "+name, http.StatusInternalServerError)
			return
		}
		if !bytes.Equal(bytes.TrimSpace(data), []byte("[]")) {
			found[name] = data
		}
	}
	body, err := json.Marshal(map[string]any{"advisories": found})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

// serveFile answers with Last-Modified and honors If-Modified-Since, as Packagist does, so warm caches revalidate.
func (m *Mirror) serveFile(w http.ResponseWriter, r *http.Request, rel string, transform func([]byte) []byte) {
	root, err := os.OpenRoot(m.Dir)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = root.Close() }()
	info, err := root.Stat(rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	data, err := m.contents(root, rel, info.ModTime(), transform)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, rel, info.ModTime(), bytes.NewReader(data))
}

func (m *Mirror) contents(root *os.Root, rel string, modTime time.Time, transform func([]byte) []byte) ([]byte, error) {
	if transform == nil {
		return root.ReadFile(rel)
	}
	if cached, ok := m.rewritten.Load(rel); ok && cached.(rewrittenFile).modTime.Equal(modTime) {
		return cached.(rewrittenFile).data, nil
	}
	data, err := root.ReadFile(rel)
	if err != nil {
		return nil, err
	}
	data = transform(data)
	m.rewritten.Store(rel, rewrittenFile{modTime: modTime, data: data})
	return data, nil
}

type countingWriter struct {
	http.ResponseWriter
	bytes *atomic.Int64
}

func (w *countingWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseWriter.Write(data)
	w.bytes.Add(int64(n))
	return n, err
}

// rewriteDistURLs points every version's dist at the mirror. Metadata that cannot be parsed is served unchanged.
func rewriteDistURLs(metadata []byte, base string) []byte {
	var file map[string]json.RawMessage
	if json.Unmarshal(metadata, &file) != nil {
		return metadata
	}
	var packages map[string][]map[string]any
	decoder := json.NewDecoder(bytes.NewReader(file["packages"]))
	decoder.UseNumber()
	if decoder.Decode(&packages) != nil {
		return metadata
	}
	for name, versions := range packages {
		for _, version := range versions {
			dist, ok := version["dist"].(map[string]any)
			reference, hasReference := dist["reference"].(string)
			if ok && hasReference {
				dist["url"] = distURL(base, name, reference)
			}
		}
	}
	encoded, err := marshal(packages, "")
	if err != nil {
		return metadata
	}
	file["packages"] = encoded
	out, err := marshal(file, "")
	if err != nil {
		return metadata
	}
	return out
}

func marshal(value any, indent string) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", indent)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimRight(out.Bytes(), "\n"), nil
}

func distURL(base, name, reference string) string {
	return base + "/dists/" + name + "/" + reference + ".zip"
}

type lockFile struct {
	raw         map[string]json.RawMessage
	Packages    []map[string]any
	PackagesDev []map[string]any
}

func readLock(data []byte) (lockFile, error) {
	var lock lockFile
	if err := json.Unmarshal(data, &lock.raw); err != nil {
		return lock, err
	}
	for key, target := range map[string]*[]map[string]any{"packages": &lock.Packages, "packages-dev": &lock.PackagesDev} {
		if raw, ok := lock.raw[key]; ok {
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			if err := decoder.Decode(target); err != nil {
				return lock, err
			}
		}
	}
	return lock, nil
}

// RewriteLock points every locked dist at the mirror and keeps all other lock data unchanged.
func RewriteLock(data []byte, base string) ([]byte, error) {
	lock, err := readLock(data)
	if err != nil {
		return nil, err
	}
	for key, packages := range map[string][]map[string]any{"packages": lock.Packages, "packages-dev": lock.PackagesDev} {
		for _, p := range packages {
			dist, ok := p["dist"].(map[string]any)
			if !ok || dist["type"] == "path" {
				continue
			}
			dist["url"] = distURL(base, p["name"].(string), dist["reference"].(string))
		}
		encoded, err := marshal(packages, "")
		if err != nil {
			return nil, err
		}
		lock.raw[key] = encoded
	}
	out, err := marshal(lock.raw, "    ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// BuildMirror downloads Packagist metadata for every name reachable from the locks' requirements,
// and the dist archive of every locked package, into dir. Existing files are kept.
func BuildMirror(ctx context.Context, client *http.Client, dir string, locks [][]byte) error {
	queue := []string{}
	var dists []map[string]any
	for _, data := range locks {
		lock, err := readLock(data)
		if err != nil {
			return err
		}
		for _, p := range append(lock.Packages, lock.PackagesDev...) {
			queue = append(queue, p["name"].(string))
			dists = append(dists, p)
		}
	}

	seen := map[string]bool{}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if seen[name] || !packageName.MatchString(name) {
			continue
		}
		seen[name] = true
		data, err := fetchCached(ctx, client, "https://repo.packagist.org/p2/"+name+".json", filepath.Join(dir, "p2", filepath.FromSlash(name)+".json"))
		if err != nil {
			return err
		}
		if data == nil {
			continue
		}
		queue = append(queue, requiredNames(data)...)
	}

	if err := buildFlexIndex(ctx, client, dir); err != nil {
		return err
	}

	for _, p := range dists {
		dist, ok := p["dist"].(map[string]any)
		if !ok || dist["type"] == "path" {
			continue
		}
		name, reference := p["name"].(string), dist["reference"].(string)
		target := filepath.Join(dir, "dists", filepath.FromSlash(name), reference+".zip")
		data, err := fetchCached(ctx, client, codeloadURL(dist["url"].(string)), target)
		if err != nil {
			return err
		}
		if data == nil {
			return fmt.Errorf("dist for %s %s not found", name, reference)
		}
	}
	var names []string
	for _, p := range dists {
		names = append(names, p["name"].(string))
	}
	return recordAdvisories(ctx, client, dir, names)
}

// advisoriesAPI is Packagist's security-advisories API, which the audit snapshot is recorded from.
const advisoriesAPI = "https://packagist.org/api/security-advisories/"

// recordAdvisories saves Packagist's advisories for every name that has no snapshot file yet, one file per
// name, empty lists included, so the mirror can tell a clean package from one it never recorded.
func recordAdvisories(ctx context.Context, client *http.Client, dir string, names []string) error {
	var missing []string
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(dir, "advisories", filepath.FromSlash(name)+".json")); err != nil && packageName.MatchString(name) && !slices.Contains(missing, name) {
			missing = append(missing, name)
		}
	}
	for batch := range slices.Chunk(missing, 50) {
		form := url.Values{"packages[]": batch}
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, advisoriesAPI, strings.NewReader(form.Encode()))
		if err != nil {
			return err
		}
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("User-Agent", "pico-benchmarks")
		response, err := client.Do(request)
		if err != nil {
			return err
		}
		var answer struct {
			Advisories json.RawMessage `json:"advisories"`
		}
		err = json.NewDecoder(io.LimitReader(response.Body, 64<<20)).Decode(&answer)
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK {
			return fmt.Errorf("POST %s: %s", advisoriesAPI, response.Status)
		}
		if err != nil {
			return fmt.Errorf("decode %s: %w", advisoriesAPI, err)
		}
		found := map[string]json.RawMessage{}
		// PHP encodes an empty map as [], which means no package in the batch has advisories.
		if !bytes.Equal(bytes.TrimSpace(answer.Advisories), []byte("[]")) {
			if err := json.Unmarshal(answer.Advisories, &found); err != nil {
				return fmt.Errorf("decode %s advisories: %w", advisoriesAPI, err)
			}
		}
		for _, name := range batch {
			data, ok := found[name]
			if !ok {
				data = json.RawMessage("[]")
			}
			path := filepath.Join(dir, "advisories", filepath.FromSlash(name)+".json")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(path, data, 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}

// buildFlexIndex caches the Flex recipe indexes and writes the versions and aliases that Flex's legacy
// endpoint mode reads, so SYMFONY_ENDPOINT can replace the GitHub indexes entirely.
func buildFlexIndex(ctx context.Context, client *http.Client, dir string) error {
	versions, aliases := map[string]json.RawMessage{}, map[string]json.RawMessage{}
	for i, url := range flexIndexes {
		data, err := fetchCached(ctx, client, url, filepath.Join(dir, "flex", fmt.Sprintf("index-%d.json", i)))
		if err != nil {
			return err
		}
		if data == nil {
			return fmt.Errorf("the Flex index %s was not found", url)
		}
		var index struct {
			Versions json.RawMessage `json:"versions"`
			Aliases  json.RawMessage `json:"aliases"`
		}
		if err := json.Unmarshal(data, &index); err != nil {
			return fmt.Errorf("decode Flex index %s: %w", url, err)
		}
		// Flex merges indexes with the first one winning, and an empty index encodes these maps as [].
		mergeFirstWins(versions, index.Versions)
		mergeFirstWins(aliases, index.Aliases)
	}
	for name, values := range map[string]map[string]json.RawMessage{"versions.json": versions, "aliases.json": aliases} {
		data, err := marshal(values, "")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "flex", name), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func mergeFirstWins(target map[string]json.RawMessage, raw json.RawMessage) {
	var values map[string]json.RawMessage
	if json.Unmarshal(raw, &values) != nil {
		return
	}
	for key, value := range values {
		if _, ok := target[key]; !ok {
			target[key] = value
		}
	}
}

// requiredNames lists package names required by any version in a Packagist v2 metadata file.
func requiredNames(metadata []byte) []string {
	var file struct {
		Packages map[string][]struct {
			Require map[string]string `json:"require"`
		} `json:"packages"`
	}
	if json.Unmarshal(metadata, &file) != nil {
		return nil
	}
	var names []string
	for _, versions := range file.Packages {
		for _, version := range versions {
			for name := range version.Require {
				if strings.Contains(name, "/") {
					names = append(names, name)
				}
			}
		}
	}
	return names
}

// fetchCached returns the file at path, downloading it first if missing. A 404 returns nil data.
func fetchCached(ctx context.Context, client *http.Client, url, path string) ([]byte, error) {
	if data, err := os.ReadFile(path); err == nil {
		return data, nil
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "pico-benchmarks")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, response.Status)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 256<<20))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	partial := path + ".partial"
	if err := os.WriteFile(partial, data, 0o644); err != nil {
		return nil, err
	}
	return data, os.Rename(partial, path)
}

var githubZipball = regexp.MustCompile(`^https://api\.github\.com/repos/([^/]+)/([^/]+)/zipball/([0-9a-f]+)$`)

// codeloadURL swaps a GitHub API zipball URL for the codeload URL it redirects to.
// Both serve the same archive, but codeload is not subject to the API's unauthenticated rate limit.
func codeloadURL(url string) string {
	parts := githubZipball.FindStringSubmatch(url)
	if parts == nil {
		return url
	}
	return "https://codeload.github.com/" + parts[1] + "/" + parts[2] + "/legacy.zip/" + parts[3]
}
