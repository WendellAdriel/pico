package benchmarks

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMirrorServesLocalMetadataAndDistsAndCountsBytes(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "p2", "acme", "lib.json"), `{"packages":{"acme/lib":[{"name":"acme/lib","version":"1.0.0","dist":{"type":"zip","url":"https://example.test/acme-lib.zip","reference":"abc123"}}]}}`)
	writeFile(t, filepath.Join(dir, "dists", "acme", "lib", "abc123.zip"), "zip-bytes")

	mirror := &Mirror{Dir: dir}
	server := httptest.NewServer(mirror)
	defer server.Close()
	mirror.URL = server.URL

	var root struct {
		MetadataURL string `json:"metadata-url"`
	}
	getJSON(t, server.URL+"/packages.json", &root)
	if root.MetadataURL != "/p2/%package%.json" {
		t.Fatalf("metadata-url is %q", root.MetadataURL)
	}

	var metadata struct {
		Packages map[string][]struct {
			Dist struct {
				URL string `json:"url"`
			} `json:"dist"`
		} `json:"packages"`
	}
	getJSON(t, server.URL+"/p2/acme/lib.json", &metadata)
	if got, want := metadata.Packages["acme/lib"][0].Dist.URL, server.URL+"/dists/acme/lib/abc123.zip"; got != want {
		t.Fatalf("dist url is %q, want %q", got, want)
	}

	body := get(t, metadata.Packages["acme/lib"][0].Dist.URL)
	if body != "zip-bytes" {
		t.Fatalf("dist body is %q", body)
	}
	if mirror.BytesServed() < int64(len("zip-bytes")) {
		t.Fatalf("bytes served is %d", mirror.BytesServed())
	}

	response, err := http.DefaultClient.Do(newRequest(t, server.URL+"/p2/acme/unknown.json"))
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown package status is %d", response.StatusCode)
	}
}

func TestMirrorRevalidatesMetadataAndServesFlexVersions(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "p2", "acme", "lib.json"), `{"packages":{}}`)
	writeFile(t, filepath.Join(dir, "flex", "versions.json"), `{"lts":"7.4"}`)
	mirror := &Mirror{Dir: dir}
	server := httptest.NewServer(mirror)
	defer server.Close()
	mirror.URL = server.URL

	first, err := http.DefaultClient.Do(newRequest(t, server.URL+"/p2/acme/lib.json"))
	if err != nil {
		t.Fatal(err)
	}
	_ = first.Body.Close()
	request := newRequest(t, server.URL+"/p2/acme/lib.json")
	request.Header.Set("If-Modified-Since", first.Header.Get("Last-Modified"))
	mirror.ResetBytes()
	second, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = second.Body.Close()
	if second.StatusCode != http.StatusNotModified || mirror.BytesServed() != 0 {
		t.Fatalf("revalidation got status %d and %d bytes", second.StatusCode, mirror.BytesServed())
	}

	if body := get(t, server.URL+"/flex/versions.json"); body != `{"lts":"7.4"}` {
		t.Fatalf("flex versions body is %q", body)
	}
}

func TestRewriteLockPointsDistsAtTheMirror(t *testing.T) {
	lock := []byte(`{"content-hash":"keep","packages":[{"name":"acme/lib","version":"1.0.0","dist":{"type":"zip","url":"https://example.test/x.zip","reference":"abc123","shasum":""}},
		{"name":"acme/app","version":"dev-main","dist":{"type":"path","url":"app","reference":"def456"}}],"packages-dev":[]}`)

	rewritten, err := RewriteLock(lock, "http://127.0.0.1:9999")
	if err != nil {
		t.Fatal(err)
	}
	text := string(rewritten)
	if !strings.Contains(text, `"url": "http://127.0.0.1:9999/dists/acme/lib/abc123.zip"`) || !strings.Contains(text, `"content-hash": "keep"`) {
		t.Fatalf("unexpected lock:\n%s", text)
	}
	if !strings.Contains(text, `"url": "app"`) {
		t.Fatalf("a path dist was rewritten:\n%s", text)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newRequest(t *testing.T, url string) *http.Request {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	return request
}

func get(t *testing.T, url string) string {
	t.Helper()
	response, err := http.DefaultClient.Do(newRequest(t, url))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func getJSON(t *testing.T, url string, target any) {
	t.Helper()
	if err := json.Unmarshal([]byte(get(t, url)), target); err != nil {
		t.Fatal(err)
	}
}

func TestCodeloadURLKeepsTheSameArchive(t *testing.T) {
	got := codeloadURL("https://api.github.com/repos/laravel/framework/zipball/0123abcd")
	if want := "https://codeload.github.com/laravel/framework/legacy.zip/0123abcd"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if other := "https://example.test/a.zip"; codeloadURL(other) != other {
		t.Fatal("non-GitHub URLs must stay unchanged")
	}
}

func TestMirrorServesTheRecordedAdvisoriesOnlyUnderAudit(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "advisories", "acme", "lib.json"), `[{"advisoryId":"PKSA-1","affectedVersions":"<2.0"}]`)
	writeFile(t, filepath.Join(dir, "advisories", "acme", "safe.json"), `[]`)
	mirror := &Mirror{Dir: dir}
	server := httptest.NewServer(mirror)
	defer server.Close()
	mirror.URL = server.URL

	var plain map[string]any
	getJSON(t, server.URL+"/packages.json", &plain)
	if _, ok := plain["security-advisories"]; ok {
		t.Fatal("the default repository advertises advisories, which would change every other scenario")
	}
	var audit struct {
		MetadataURL string `json:"metadata-url"`
		Advisories  struct {
			Metadata bool   `json:"metadata"`
			APIURL   string `json:"api-url"`
		} `json:"security-advisories"`
	}
	getJSON(t, server.URL+"/audit/packages.json", &audit)
	if audit.MetadataURL != "/p2/%package%.json" || audit.Advisories.APIURL != server.URL+"/audit/api/security-advisories/" {
		t.Fatalf("audit root is %+v", audit)
	}

	post := func(form string) (int, string) {
		t.Helper()
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, audit.Advisories.APIURL, strings.NewReader(form))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = response.Body.Close() }()
		body, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(body)
	}
	// Composer and Pico send http_build_query(['packages' => $names]): packages[0]=...&packages[1]=...
	status, body := post("packages%5B0%5D=acme%2Flib&packages%5B1%5D=acme%2Fsafe")
	var answer struct {
		Advisories map[string][]map[string]any `json:"advisories"`
	}
	if err := json.Unmarshal([]byte(body), &answer); err != nil || status != http.StatusOK {
		t.Fatalf("status %d, body %s", status, body)
	}
	if len(answer.Advisories) != 1 || answer.Advisories["acme/lib"][0]["advisoryId"] != "PKSA-1" {
		t.Fatalf("advisories are %v", answer.Advisories)
	}
	// A name the snapshot never recorded fails the request, so an incomplete snapshot can't pass as clean.
	if status, _ := post("packages%5B0%5D=acme%2Flib&packages%5B1%5D=acme%2Funrecorded"); status == http.StatusOK {
		t.Fatal("an unrecorded name was answered")
	}
}
