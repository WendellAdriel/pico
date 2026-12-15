package transport

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

type testIO struct {
	mu          sync.Mutex
	messages    []string
	interactive bool
	answers     []string
}

func (t *testIO) Interactive() bool { return t.interactive }

func (t *testIO) WriteErrorAt(_ ui.Verbosity, message string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.messages = append(t.messages, message)
}

func (t *testIO) answer() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.answers) == 0 {
		return ""
	}
	a := t.answers[0]
	t.answers = t.answers[1:]
	return a
}

func (t *testIO) Ask(context.Context, ui.Question, string) (string, error)    { return t.answer(), nil }
func (t *testIO) Choose(context.Context, ui.Question, string) (string, error) { return t.answer(), nil }
func (t *testIO) AskSecret(context.Context, ui.Question) (string, error)      { return t.answer(), nil }
func (t *testIO) Confirm(context.Context, ui.Question, bool) (bool, error)    { return true, nil }
func (t *testIO) output() string                                              { return strings.Join(t.messages, "\n") }

func testConfig(t *testing.T, settings map[string]any) *composerconfig.Config {
	t.Helper()
	config := composerconfig.New(func(string) (string, bool) { return "", false }, false, t.TempDir())
	encoded, err := json.Marshal(map[string]any{"config": settings})
	if err != nil {
		t.Fatal(err)
	}
	values, err := phpjson.Decode(encoded, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.Merge(values, "test"); err != nil {
		t.Fatal(err)
	}
	return config
}

type fixture struct {
	downloader *Downloader
	auth       *Auth
	io         *testIO
}

func newFixture(t *testing.T, settings Settings, creds composerconfig.Authentications, env map[string]string) fixture {
	t.Helper()
	io := &testIO{}
	config := testConfig(t, map[string]any{"secure-http": false})
	auth := NewAuth(config, io, creds)
	auth.GitConfig = func(context.Context, string) (string, bool) { return "", false }
	if settings.MaxJobs == 0 {
		settings.MaxJobs = 12
	}
	if settings.UserAgent == "" {
		settings.UserAgent = UserAgent(UserAgentInfo{})
	}
	d, err := New(settings, auth, io, NewProxies(func(name string) string { return env[name] }))
	if err != nil {
		t.Fatal(err)
	}
	return fixture{d, auth, io}
}

func str(s string) *string { return &s }

func TestGetSendsUserAgentAndReturnsBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Agent", r.UserAgent())
		_, _ = w.Write([]byte("hello"))
	}))
	defer server.Close()
	f := newFixture(t, Settings{}, nil, nil)
	resp, err := f.downloader.Get(t.Context(), server.URL+"/x", Options{})
	if err != nil {
		t.Fatal(err)
	}
	agent, _ := resp.Header("x-agent")
	if string(resp.Body) != "hello" || resp.StatusCode != 200 || !strings.HasPrefix(agent, "Pico/") {
		t.Fatalf("got %d %q agent %q", resp.StatusCode, resp.Body, agent)
	}
	if resp.StatusMessage() != "HTTP/1.1 200 OK" {
		t.Fatalf("status line %q", resp.StatusMessage())
	}
}

// Credentials belong to one origin: a redirect to another host must not carry them, and an
// Authorization header the caller set is dropped too (GHSA-x82q-x274-r6pq, Composer 672eb25a9). So is a
// custom header such as X-Api-Key, which a same-origin redirect keeps (Composer #13384, after 2.11.4).
func TestRedirectToAnotherOriginDropsCredentials(t *testing.T) {
	var seen sync.Map
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Store("other", r.Header.Get("Authorization")+"|"+r.Header.Get("Cookie")+"|"+r.Header.Get("X-Api-Key"))
		_, _ = w.Write([]byte("mirror"))
	}))
	defer other.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Store(r.URL.Path, r.Header.Get("Authorization"))
		seen.Store(r.URL.Path+" key", r.Header.Get("X-Api-Key"))
		switch r.URL.Path {
		case "/same":
			http.Redirect(w, r, "/final", http.StatusFound)
		case "/away":
			http.Redirect(w, r, other.URL+"/file", http.StatusFound)
		default:
			_, _ = w.Write([]byte("ok"))
		}
	}))
	defer origin.Close()
	host := strings.TrimPrefix(origin.URL, "http://")
	f := newFixture(t, Settings{}, composerconfig.Authentications{host: {Username: "user", Password: str("secret")}}, nil)

	if _, err := f.downloader.Get(t.Context(), origin.URL+"/same", Options{Headers: []string{"X-Api-Key: k"}}); err != nil {
		t.Fatal(err)
	}
	if v, _ := seen.Load("/final"); v == "" {
		t.Fatal("a same-origin redirect lost its credentials")
	}
	if v, _ := seen.Load("/final key"); v != "k" {
		t.Fatalf("a same-origin redirect sent X-Api-Key %q, want k", v)
	}
	resp, err := f.downloader.Get(t.Context(), origin.URL+"/away", Options{Headers: []string{"Authorization: Bearer caller", "Cookie: a=b", "X-Api-Key: k"}})
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := seen.Load("/away"); v != "Bearer caller" && v != "Basic dXNlcjpzZWNyZXQ=" {
		t.Fatalf("first request sent %q", v)
	}
	if v, _ := seen.Load("other"); v != "||" || string(resp.Body) != "mirror" {
		t.Fatalf("other origin got credentials %q", v)
	}
}

// Misleading host names do not pick up another host's credentials.
func TestCredentialsMatchTheExactOrigin(t *testing.T) {
	var got atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.Header.Get("Authorization"))
	}))
	defer server.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	creds := composerconfig.Authentications{
		"localhost.evil:" + port: {Username: "a", Password: str("b")},
		"127.0.0.1":              {Username: "no-port", Password: str("b")},
	}
	f := newFixture(t, Settings{}, creds, nil)
	if _, err := f.downloader.Get(t.Context(), server.URL, Options{}); err != nil {
		t.Fatal(err)
	}
	if v := got.Load(); v != "" {
		t.Fatalf("sent %q to an origin without credentials", v)
	}
}

func TestUnauthorizedWithoutInteractionFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	f := newFixture(t, Settings{}, nil, nil)
	_, err := f.downloader.Get(t.Context(), server.URL+"/private", Options{})
	want := "The '" + server.URL + "/private' URL required authentication (HTTP 401).\nYou must be using the interactive console to authenticate"
	if err == nil || err.Error() != want || StatusCode(err) != 401 {
		t.Fatalf("got %v", err)
	}
}

func TestUnauthorizedAsksForCredentialsAndRetries(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, pass, ok := r.BasicAuth(); ok && user == "me" && pass == "pw" {
			_, _ = w.Write([]byte("secret"))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	f := newFixture(t, Settings{}, nil, nil)
	f.io.interactive = true
	f.io.answers = []string{"me", "pw"}
	resp, err := f.downloader.Get(t.Context(), server.URL, Options{})
	if err != nil || string(resp.Body) != "secret" {
		t.Fatalf("got %v %v", resp, err)
	}
	f.io.answers = []string{"me", "wrong"}
	_, err = f.downloader.Get(t.Context(), strings.Replace(server.URL, "127.0.0.1", "localhost", 1), Options{})
	if err == nil || !strings.Contains(err.Error(), "Invalid credentials (HTTP 401)") {
		t.Fatalf("got %v", err)
	}
}

func TestRateLimitWaitsForRetryAfter(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()
	f := newFixture(t, Settings{}, nil, nil)
	start := time.Now()
	resp, err := f.downloader.Get(t.Context(), server.URL, Options{})
	if err != nil || string(resp.Body) != "ok" {
		t.Fatalf("got %v %v", resp, err)
	}
	if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
		t.Fatalf("retried after %v", elapsed)
	}
	if !strings.Contains(f.io.output(), "is rate limiting requests") {
		t.Fatalf("no warning: %s", f.io.output())
	}
}

func TestRateLimitWithoutRetryAfterFails(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"slow down"}`))
	}))
	defer server.Close()
	f := newFixture(t, Settings{}, nil, nil)
	_, err := f.downloader.Get(t.Context(), server.URL, Options{})
	if err == nil || calls.Load() != 1 || StatusCode(err) != 429 || !strings.Contains(err.Error(), `{"error":"slow down"}`) {
		t.Fatalf("got %v after %d calls", err, calls.Load())
	}
}

func TestServerErrorsAreRetriedThreeTimes(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()
	f := newFixture(t, Settings{}, nil, nil)
	_, err := f.downloader.Get(t.Context(), server.URL, Options{})
	if err == nil || calls.Load() != 4 || !strings.Contains(err.Error(), "(HTTP/1.1 502 Bad Gateway)") {
		t.Fatalf("got %v after %d calls", err, calls.Load())
	}
	calls.Store(0)
	_, err = f.downloader.Get(t.Context(), server.URL, Options{Method: "POST", Body: []byte("x")})
	if err == nil || calls.Load() != 1 {
		t.Fatalf("POST was retried: %d calls", calls.Load())
	}
	// A POST its caller marks idempotent, as the advisories and filter list queries are, is retried.
	calls.Store(0)
	_, err = f.downloader.Get(t.Context(), server.URL, Options{Method: "POST", Body: []byte("x"), Idempotent: true})
	if err == nil || calls.Load() != 4 {
		t.Fatalf("idempotent POST: got %v after %d calls", err, calls.Load())
	}
}

func TestTruncatedResponseIsRetriedThenFails(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("short"))
	}))
	defer server.Close()
	f := newFixture(t, Settings{}, nil, nil)
	_, err := f.downloader.Get(t.Context(), server.URL, Options{})
	if err == nil || calls.Load() != 4 {
		t.Fatalf("got %v after %d calls", err, calls.Load())
	}
}

func TestStalledTransferFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "10")
		_, _ = w.Write([]byte("a"))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer server.Close()
	f := newFixture(t, Settings{StallTimeout: 200 * time.Millisecond}, nil, nil)
	_, err := f.downloader.Get(t.Context(), server.URL, Options{Method: "POST"})
	if err == nil || !strings.Contains(err.Error(), "COMPOSER_HTTP_STALL_TIMEOUT") {
		t.Fatalf("got %v", err)
	}
}

func TestDisabledNetwork(t *testing.T) {
	f := newFixture(t, Settings{DisableNetwork: true}, nil, nil)
	_, err := f.downloader.Get(t.Context(), "https://repo.packagist.org/packages.json", Options{})
	if err == nil || err.Error() != "Network disabled, request canceled: https://repo.packagist.org/packages.json" || StatusCode(err) != 499 {
		t.Fatalf("got %v", err)
	}
	resp, err := f.downloader.Get(t.Context(), "https://repo.packagist.org/packages.json", Options{Headers: []string{"If-Modified-Since: x"}})
	if err != nil || resp.StatusCode != 304 {
		t.Fatalf("got %v %v", resp, err)
	}
	local := filepath.Join(t.TempDir(), "packages.json")
	if err := os.WriteFile(local, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	resp, err = f.downloader.Get(t.Context(), local, Options{})
	if err != nil || string(resp.Body) != `{}` {
		t.Fatalf("local file: got %v %v", resp, err)
	}
}

func TestCopyEnforcesMaxFileSizeWithoutContentLength(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.(http.Flusher).Flush()
		_, _ = w.Write(make([]byte, 5000))
	}))
	defer server.Close()
	f := newFixture(t, Settings{}, nil, nil)
	dir := t.TempDir()
	_, err := f.downloader.Copy(t.Context(), server.URL+"/a.zip", filepath.Join(dir, "a.zip"), Options{MaxFileSize: 100})
	if err == nil || !strings.HasPrefix(err.Error(), "Maximum allowed download size reached. Downloaded 101 of allowed 100 bytes for ") {
		t.Fatalf("got %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("left files: %v", entries)
	}
	if _, err := f.downloader.Copy(t.Context(), server.URL+"/b.zip", filepath.Join(dir, "b.zip"), Options{MaxFileSize: 5000}); err != nil {
		t.Fatalf("exact size: %v", err)
	}
}

func TestCopyWritesOnlyOnSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("archive"))
	}))
	defer server.Close()
	f := newFixture(t, Settings{}, nil, nil)
	dir := t.TempDir()
	target := filepath.Join(dir, "a.zip")
	if _, err := f.downloader.Copy(t.Context(), server.URL+"/a.zip", target, Options{}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(target); string(data) != "archive" {
		t.Fatalf("wrote %q", data)
	}
	missing := filepath.Join(dir, "b.zip")
	if _, err := f.downloader.Copy(t.Context(), server.URL+"/missing", missing, Options{}); StatusCode(err) != 404 {
		t.Fatalf("got %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("left files: %v", entries)
	}
}

func TestSecureHTTPRejectsPlainURLs(t *testing.T) {
	f := newFixture(t, Settings{SecureHTTP: true}, nil, nil)
	_, err := f.downloader.Get(t.Context(), "http://user:pass@example.com/packages.json", Options{})
	want := "Your configuration does not allow connections to http://user:***@example.com/packages.json. See https://getcomposer.org/doc/06-config.md#secure-http for details."
	if err == nil || err.Error() != want {
		t.Fatalf("got %v", err)
	}
	f = newFixture(t, Settings{SecureHTTP: true, SecureSVNDomains: []string{"svn.example.com"}}, nil, nil)
	if err := f.downloader.ProhibitURL("svn://svn.example.com/repo", SSLOptions{}); err != nil {
		t.Errorf("a secure-svn-domains host: %v", err)
	}
	want = "Your configuration does not allow connections to svn://other.example.com/repo. See https://getcomposer.org/doc/06-config.md#secure-svn-domains for details."
	if err := f.downloader.ProhibitURL("svn://other.example.com/repo", SSLOptions{}); err == nil || err.Error() != want {
		t.Errorf("another svn host: %v", err)
	}
}

func TestMaxFileSize(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 100)))
	}))
	defer server.Close()
	f := newFixture(t, Settings{}, nil, nil)
	_, err := f.downloader.Get(t.Context(), server.URL, Options{MaxFileSize: 10})
	if err == nil || !strings.Contains(err.Error(), "Maximum allowed download size reached") {
		t.Fatalf("got %v", err)
	}
}

func TestParallelRequestsStayWithinMaxJobs(t *testing.T) {
	var running, peak atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := running.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		running.Add(-1)
	}))
	defer server.Close()
	f := newFixture(t, Settings{MaxJobs: 3}, nil, nil)
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			if _, err := f.downloader.Get(context.Background(), fmt.Sprintf("%s/%d", server.URL, i), Options{}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if peak.Load() > 3 {
		t.Fatalf("%d requests ran at once", peak.Load())
	}
}

func TestRequestsGoThroughTheProxyUnlessExcluded(t *testing.T) {
	var proxied atomic.Value
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied.Store(r.URL.String() + "|" + r.Header.Get("Proxy-Authorization"))
		_, _ = w.Write([]byte("via proxy"))
	}))
	defer proxy.Close()
	proxyURL, _ := url.Parse(proxy.URL)
	env := map[string]string{"http_proxy": "http://u:p@" + proxyURL.Host, "no_proxy": "excluded.test"}
	f := newFixture(t, Settings{}, nil, env)
	resp, err := f.downloader.Get(t.Context(), "http://example.test/p.json", Options{})
	if err != nil || string(resp.Body) != "via proxy" {
		t.Fatalf("got %v %v", resp, err)
	}
	if v := proxied.Load(); v != "http://example.test/p.json|Basic dTpw" {
		t.Fatalf("proxy saw %v", v)
	}
	if _, err := f.downloader.Get(t.Context(), "http://excluded.test/p.json", Options{}); err == nil {
		t.Fatal("no_proxy host went through the proxy")
	}
}

// Pico runs 24 requests at once by default, twice Composer's 12; COMPOSER_MAX_PARALLEL_HTTP still sets
// it, clamped to 1-50 as Composer does.
func TestMaxJobsDefaultsTo50(t *testing.T) {
	config := composerconfig.New(func(string) (string, bool) { return "", false }, false, t.TempDir())
	for raw, want := range map[string]int{"": 50, "12": 12, "0": 1, "99": 50, "many": 50} {
		settings, err := SettingsFrom(config, func(name string) (string, bool) {
			return raw, name == "COMPOSER_MAX_PARALLEL_HTTP" && raw != ""
		})
		if err != nil {
			t.Fatal(err)
		}
		if settings.MaxJobs != want {
			t.Errorf("COMPOSER_MAX_PARALLEL_HTTP=%q gives %d jobs, want %d", raw, settings.MaxJobs, want)
		}
	}
}

// Files come over HTTP/1.1, one connection each, which downloaded 257 GitHub archives 8% faster than
// multiplexing them on one HTTP/2 connection; metadata keeps HTTP/2.
func TestFilesUseHTTP1AndMetadataHTTP2(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proto := "HTTP/1.1"
		if r.ProtoMajor == 2 {
			proto = "HTTP/2.0"
		}
		_, _ = w.Write([]byte(proto))
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, Settings{CAFile: ca}, nil, nil)
	got, err := f.downloader.Get(context.Background(), server.URL, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Body) != "HTTP/2.0" {
		t.Errorf("metadata came over %s", got.Body)
	}
	file := filepath.Join(t.TempDir(), "dist.zip")
	if _, err := f.downloader.Copy(context.Background(), server.URL, file, Options{}); err != nil {
		t.Fatal(err)
	}
	if body, _ := os.ReadFile(file); string(body) != "HTTP/1.1" {
		t.Errorf("the file came over %s", body)
	}
}

// githubFixture serves a GitHub Enterprise-style origin on server, with a token for it (ec0337d29).
func githubFixture(t *testing.T, server *httptest.Server) (fixture, string) {
	t.Helper()
	origin := strings.TrimPrefix(server.URL, "http://")
	io := &testIO{}
	auth := NewAuth(testConfig(t, map[string]any{"secure-http": false, "github-domains": []string{origin}}), io,
		composerconfig.Authentications{origin: {Username: "abc", Password: str("x-oauth-basic")}})
	auth.GitConfig = func(context.Context, string) (string, bool) { return "", false }
	d, err := New(Settings{MaxJobs: 12, UserAgent: UserAgent(UserAgentInfo{}), GitHubDomains: []string{origin}}, auth, io, NewProxies(func(string) string { return "" }))
	if err != nil {
		t.Fatal(err)
	}
	return fixture{d, auth, io}, origin
}

// Composer's CurlDownloaderTest::testTokenRefusedForAnOwnerIsLeftOutOfLaterRequestsForThatOwner.
func TestTokenRefusedForAnOwnerIsLeftOutOfLaterRequestsForThatOwner(t *testing.T) {
	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authenticated := r.Header.Get("Authorization") != ""
		private := strings.Contains(r.URL.Path, "/private/")
		entry := strings.Split(r.URL.Path, "/")[5]
		if authenticated {
			entry += " with token"
		}
		mu.Lock()
		requests = append(requests, entry)
		mu.Unlock()
		// The token only works for the private repository.
		if authenticated != private && strings.Contains(r.URL.Path, "/acme/") {
			if private {
				w.WriteHeader(http.StatusNotFound)
			} else {
				w.WriteHeader(http.StatusForbidden)
			}
		}
	}))
	defer server.Close()
	f, _ := githubFixture(t, server)
	for _, repo := range []string{"acme/public", "acme/other-public", "acme/private", "other/public"} {
		if _, err := f.downloader.Get(t.Context(), server.URL+"/api/v3/repos/"+repo+"/zipball/abc", Options{}); err != nil {
			t.Fatalf("%s: %v", repo, err)
		}
	}
	want := []string{"public with token", "public", "other-public", "private", "private with token", "public with token"}
	if fmt.Sprint(requests) != fmt.Sprint(want) {
		t.Errorf("requests = %q, want %q", requests, want)
	}
	if !strings.Contains(f.io.output(), "Retrying "+server.URL+"/api/v3/repos/acme/public/zipball/abc without authentication as GitHub refused the token") {
		t.Errorf("no retry message:\n%s", f.io.output())
	}
}

// Composer's CurlDownloaderTest::testMissingFileInARepositoryKnownToBePublicIsNotReportedAsARefusedToken.
func TestMissingFileInAPublicRepositoryIsNotReportedAsARefusedToken(t *testing.T) {
	var mu sync.Mutex
	var requests []bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authenticated := r.Header.Get("Authorization") != ""
		mu.Lock()
		requests = append(requests, authenticated)
		mu.Unlock()
		switch {
		case authenticated:
			w.WriteHeader(http.StatusForbidden)
		case strings.Contains(r.URL.Path, "/contents/"):
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	f, _ := githubFixture(t, server)
	if _, err := f.downloader.Get(t.Context(), server.URL+"/api/v3/repos/acme/sdk", Options{}); err != nil {
		t.Fatal(err)
	}
	_, err := f.downloader.Get(t.Context(), server.URL+"/api/v3/repos/acme/sdk/contents/composer.json?ref=abc", Options{})
	if StatusCode(err) != 404 {
		t.Errorf("got %v, want the 404", err)
	}
	if fmt.Sprint(requests) != "[true false false]" {
		t.Errorf("requests with a token = %v, want [true false false]", requests)
	}
}

// Composer's CurlDownloaderTest::testReasonWhyGitHubRefusedTheTokenIsReportedWhenTheRequestFailsWithoutItToo
// and AuthHelperTest::testPromptAuthIfNeededReportsWhyGitHubRefusedTheTokenWhenNotInteractive.
func TestReasonWhyGitHubRefusedTheTokenIsReported(t *testing.T) {
	var mu sync.Mutex
	var requests []bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authenticated := r.Header.Get("Authorization") != ""
		mu.Lock()
		requests = append(requests, authenticated)
		mu.Unlock()
		if !authenticated {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("{\"message\":\"`acme` forbids access via a personal access token (classic).\",\"status\":\"403\"}"))
	}))
	defer server.Close()
	f, origin := githubFixture(t, server)
	url := server.URL + "/api/v3/repos/acme/sdk/zipball/abc"
	_, err := f.downloader.Get(t.Context(), url, Options{})
	want := "Could not authenticate against " + origin + ": Could not fetch " + url + ": `acme` forbids access via a personal access token (classic)."
	if err == nil || err.Error() != want || StatusCode(err) != 401 {
		t.Errorf("got %v, want %q", err, want)
	}
	if fmt.Sprint(requests) != "[true false]" {
		t.Errorf("requests with a token = %v, want [true false]", requests)
	}
}
