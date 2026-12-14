package transport

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpurl"
	"github.com/WendellAdriel/pico/internal/ui"
)

const (
	maxRedirects  = 20
	maxRetries    = 3
	maxRetryAfter = 60
	connectTimout = 10 * time.Second
	// requestTimeout is max(default_socket_timeout, 300) seconds, as Composer sets CURLOPT_TIMEOUT.
	requestTimeout = 300 * time.Second
	// APITimeout is the http timeout Composer sets for the advisory and filter list APIs.
	APITimeout = 10 * time.Second
)

// Options are the per-request settings Composer passes as transport options.
type Options struct {
	Method  string
	Headers []string
	Body    []byte
	// MaxFileSize fails the request once the body grows past it; 0 means no limit.
	MaxFileSize int64
	// Timeout is the http timeout option, replacing the 300s request timeout when set.
	Timeout time.Duration
	// NoAuthRetry is retry-auth-failure set to false: a 401 or 403 fails without asking for credentials.
	NoAuthRetry bool
	// Idempotent marks a request other than GET that is safe to send again, so it is retried like a GET.
	Idempotent bool
	SSL        SSLOptions
	// PreventURLAccess and PreventIPAccess block a URL or a server IP before anything is sent.
	PreventURLAccess func(url string) bool
	PreventIPAccess  func(ip string) bool
}

// retryableMethod is isRetryableMethod: a GET, or another request its caller marks idempotent.
func (o Options) retryableMethod() bool {
	return o.Method == "" || o.Method == "GET" || o.Idempotent
}

// SSLOptions are a repository's "ssl" transport options.
type SSLOptions struct {
	CAFile, CAPath string
	VerifyPeer     *bool
	VerifyPeerName *bool
	LocalCert      string
	LocalPK        string
	Passphrase     string
}

// Settings configure a Downloader, from Composer's config and environment.
type Settings struct {
	// DisableNetwork is COMPOSER_DISABLE_NETWORK.
	DisableNetwork bool
	// MaxJobs is COMPOSER_MAX_PARALLEL_HTTP, defaultMaxJobs by default.
	MaxJobs int
	// StallTimeout is COMPOSER_HTTP_STALL_TIMEOUT, 30s by default; 0 turns the check off.
	StallTimeout time.Duration
	// IPResolve is 4 or 6 from COMPOSER_IPRESOLVE, 0 for both.
	IPResolve int
	CAFile    string
	CAPath    string
	// DisableTLS is the disable-tls setting.
	DisableTLS bool
	SecureHTTP bool
	// SecureSVNDomains are the hosts secure-http still allows over svn://.
	SecureSVNDomains []string
	GitHubDomains    []string
	GitLabDomains    []string
	UserAgent        string
}

// defaultMaxJobs is 50, Composer's cap, where Composer defaults to 12: a 259-package cold install from
// GitHub took 2.5 s against 3.4 s at 24, and resolution took no longer.
const defaultMaxJobs = 50

// SettingsFrom reads the Downloader settings Composer takes from config and the environment.
func SettingsFrom(config *composerconfig.Config, getenv func(string) (string, bool)) (Settings, error) {
	s := Settings{MaxJobs: defaultMaxJobs, StallTimeout: 30 * time.Second}
	env := func(name string) string {
		v, _ := getenv(name)
		return v
	}
	s.DisableNetwork = phpjson.Truthy(env("COMPOSER_DISABLE_NETWORK"))
	if raw, ok := getenv("COMPOSER_MAX_PARALLEL_HTTP"); ok && phpjson.IsNumeric(raw) {
		s.MaxJobs = int(max(1, min(50, phpjson.ToInt(raw))))
	}
	if raw := env("COMPOSER_HTTP_STALL_TIMEOUT"); raw != "" && strings.Trim(raw, "0123456789") == "" {
		seconds, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			seconds = math.MaxInt64 / int64(time.Second)
		}
		s.StallTimeout = time.Duration(min(seconds, math.MaxInt64/int64(time.Second))) * time.Second
	}
	switch env("COMPOSER_IPRESOLVE") {
	case "4":
		s.IPResolve = 4
	case "6":
		s.IPResolve = 6
	}
	get := func(key string) any {
		v, _ := config.Get(key, 0)
		return v
	}
	s.DisableTLS = get("disable-tls") == true
	s.SecureHTTP = phpjson.Truthy(get("secure-http"))
	if !s.DisableTLS {
		s.CAFile = phpjson.ToString(get("cafile"))
		s.CAPath = phpjson.ToString(get("capath"))
	}
	for key, target := range map[string]*[]string{"github-domains": &s.GitHubDomains, "gitlab-domains": &s.GitLabDomains, "secure-svn-domains": &s.SecureSVNDomains} {
		if arr, ok := get(key).(*phpjson.Array); ok {
			for _, v := range arr.Values() {
				*target = append(*target, phpjson.ToString(v))
			}
		}
	}
	return s, nil
}

// Downloader is Composer's HttpDownloader and CurlDownloader: it runs at most MaxJobs requests at
// once, follows redirects, retries, asks for credentials, and writes downloads to files. It is safe
// for concurrent use; callers start one goroutine per request they want in parallel.
type Downloader struct {
	settings Settings
	auth     *Auth
	io       IO
	proxies  *Proxies
	slots    chan struct{}
	// Warned is per-process state that Composer keeps on Config: hosts already warned about.
	mu         sync.Mutex
	holds      map[string]*hold
	distrusted map[string]string
	// refusedTokens holds the responses in which GitHub refused the token, by origin and repository
	// owner; publicRepositories the repositories that answered without it, by origin, owner and name.
	refusedTokens      map[string]*Response
	publicRepositories map[string]bool
	transports         map[transportKey]*http.Transport
	warnedHosts        map[string]bool
	warnedTLS          map[string]bool
	shownWarnings      map[string]bool
	tlsDefaults        tlsDefaults
}

type hold struct {
	until      time.Time
	statusCode int
	announced  bool
}

type tlsDefaults struct {
	roots *x509.CertPool
}

type transportKey struct {
	ssl       SSLOptions
	ipResolve int
	checkIP   bool
	// files is set for downloads to a file, which get their own HTTP/1.1 connections.
	files bool
}

// New returns a Downloader. It fails like Composer when the configured cafile or capath cannot be used.
func New(settings Settings, auth *Auth, io IO, proxies *Proxies) (*Downloader, error) {
	if settings.MaxJobs <= 0 {
		settings.MaxJobs = defaultMaxJobs
	}
	d := &Downloader{
		settings:           settings,
		auth:               auth,
		io:                 io,
		proxies:            proxies,
		slots:              make(chan struct{}, settings.MaxJobs),
		holds:              map[string]*hold{},
		distrusted:         map[string]string{},
		refusedTokens:      map[string]*Response{},
		publicRepositories: map[string]bool{},
		transports:         map[transportKey]*http.Transport{},
		warnedHosts:        map[string]bool{},
		warnedTLS:          map[string]bool{},
		shownWarnings:      map[string]bool{},
	}
	if proxies == nil {
		d.proxies = NewProxies(os.Getenv)
	}
	if auth != nil {
		auth.downloader = d
	}
	if settings.DisableTLS {
		d.notify(ui.Normal, ui.Warning("<warning>You are running Pico with SSL/TLS protection disabled.</warning>",
			"TLS is off", "Downloads are not protected against tampering.").WithTry("pico config --unset disable-tls"))
		return d, nil
	}
	roots, err := loadRoots(settings.CAFile, settings.CAPath)
	if err != nil {
		return nil, err
	}
	d.tlsDefaults.roots = roots
	return d, nil
}

func (d *Downloader) notify(v ui.Verbosity, n ui.Notice) {
	if d.io != nil {
		ui.Report(d.io, v, n)
	}
}

func (d *Downloader) writeError(v ui.Verbosity, message string) {
	if d.io != nil {
		d.io.WriteErrorAt(v, message)
	}
}

// loadRoots reads cafile and capath the way getTlsDefaults validates them. With neither set, Go
// uses the system's roots.
func loadRoots(cafile, capath string) (*x509.CertPool, error) {
	if cafile == "" && capath == "" {
		return nil, nil
	}
	pool := x509.NewCertPool()
	if cafile != "" {
		data, err := os.ReadFile(cafile)
		if err != nil || !pool.AppendCertsFromPEM(data) {
			return nil, &TransportError{Message: "The configured cafile was not valid or could not be read."}
		}
	}
	if capath != "" {
		entries, err := os.ReadDir(capath)
		if err != nil {
			return nil, &TransportError{Message: "The configured capath was not valid or could not be read."}
		}
		for _, entry := range entries {
			if data, err := os.ReadFile(filepath.Join(capath, entry.Name())); err == nil {
				pool.AppendCertsFromPEM(data)
			}
		}
	}
	return pool, nil
}

// Get downloads url into memory.
func (d *Downloader) Get(ctx context.Context, rawURL string, opts Options) (*Response, error) {
	return d.run(ctx, rawURL, opts, "")
}

// PartialPath is where Copy writes the file to while it downloads, so a caller can watch it grow.
func PartialPath(to string) string { return to + "~" }

// Copy downloads url to the file to. The file appears only when the download succeeds.
func (d *Downloader) Copy(ctx context.Context, rawURL, to string, opts Options) (*Response, error) {
	return d.run(ctx, rawURL, opts, to)
}

var httpURL = lazyregexp.New(`^[hH][tT][tT][pP][sS]?://`)

// readLocal is RemoteFilesystem reading a URL that is not http(s), a local path or file:// URL,
// with file_get_contents. The response has no status, as PHP streams give no headers for files.
func (d *Downloader) readLocal(rawURL, copyTo string) (*Response, error) {
	d.writeError(ui.Debug, "Reading "+Sanitize(rawURL))
	path := rawURL
	if len(path) >= 7 && strings.EqualFold(path[:7], "file://") {
		path = path[7:]
	}
	body, err := os.ReadFile(path) // #nosec G304 -- a repository URL the user configured.
	if err != nil {
		return nil, &TransportError{Message: `The "` + rawURL + `" file could not be downloaded: Failed to open stream: ` + fsutil.StreamError(err)}
	}
	if copyTo == "" {
		return &Response{URL: rawURL, Body: body}, nil
	}
	if err := os.WriteFile(copyTo, body, 0o644); err != nil { // #nosec G306 G703 -- the caller picks the target; downloads stay readable.
		return nil, &TransportError{Message: `The "` + rawURL + `" file could not be written to ` + copyTo + ": " + err.Error()}
	}
	return &Response{URL: rawURL}, nil
}

var urlCredentials = lazyregexp.New(`^[hH][tT][tT][pP][sS]?://([^:/]+):([^@/]+)@([^/]+)`)

type attempt struct {
	url         string
	origin      string
	headers     []string
	redirects   int
	retries     int
	authRetries int
	storeAuth   any
	ipResolve   int
	// authFailure is the response that refused the credentials, when the request goes again without them.
	authFailure *Response
	// authenticated reports whether the last request carried credentials.
	authenticated bool
}

func (d *Downloader) run(ctx context.Context, rawURL string, opts Options, copyTo string) (*Response, error) {
	if rawURL == "" {
		return nil, errors.New("$url must not be an empty string")
	}
	a := attempt{url: rawURL, origin: Origin(d.settings.GitLabDomains, rawURL), headers: opts.Headers, storeAuth: false, ipResolve: d.settings.IPResolve}
	if m := urlCredentials.FindStringSubmatch(rawURL); m != nil && d.auth != nil {
		d.auth.set(a.origin, phpurl.RawURLDecode(m[1]), phpurl.RawURLDecode(m[2]))
	}
	if !httpURL.MatchString(rawURL) {
		return d.readLocal(rawURL, copyTo)
	}
	if d.settings.DisableNetwork {
		for _, header := range opts.Headers {
			if strings.Contains(strings.ToLower(header), "if-modified-since") {
				return &Response{URL: rawURL, StatusCode: 304}, nil
			}
		}
		return nil, &TransportError{Message: "Network disabled, request canceled: " + Sanitize(rawURL), StatusCode: 499}
	}
	for {
		if err := d.waitForOrigin(ctx, a.origin); err != nil {
			return nil, err
		}
		select {
		case d.slots <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		resp, failure, err := d.send(ctx, &a, opts, copyTo)
		<-d.slots
		if err != nil {
			return nil, err
		}
		if failure != nil {
			if err := d.retryAfterFailure(ctx, &a, opts, failure); err != nil {
				return nil, err
			}
			continue
		}
		next, err := d.handle(ctx, &a, opts, copyTo, resp)
		if err != nil || !next {
			if err != nil && copyTo != "" {
				_ = os.Remove(PartialPath(copyTo))
			}
			return resp, err
		}
	}
}

// failure is a request that failed before a response, with what decides whether it is retried.
type failure struct {
	err       error
	retryable bool
	refused   bool
}

func (d *Downloader) retryAfterFailure(ctx context.Context, a *attempt, opts Options, f *failure) error {
	if !f.retryable || !opts.retryableMethod() || a.retries >= maxRetries {
		return f.err
	}
	a.retries++
	if f.refused && a.ipResolve == 0 {
		a.ipResolve = 4
	}
	d.writeError(ui.Debug, fmt.Sprintf("Retrying (%d) %s due to %s", a.retries, Sanitize(a.url), f.err))
	return d.delay(ctx, a, 0, 0)
}

// handle applies Composer's response rules. It reports whether the request must be sent again.
func (d *Downloader) handle(ctx context.Context, a *attempt, opts Options, copyTo string, resp *Response) (bool, error) {
	status := resp.StatusCode
	warningsShown := false
	if status >= 300 && isJSONResponse(resp) {
		if data, err := phpjson.Decode(resp.Body, true); err == nil {
			warningsShown = d.OutputWarnings(a.origin, data)
		}
	}
	if d.retryWithoutAuthNeeded(a, opts, resp) {
		d.writeError(ui.Debug, "Retrying "+Sanitize(a.url)+" without authentication as GitHub refused the token")
		if ownerKey := repositoryKey(a.origin, a.url, true); ownerKey != "" {
			d.mu.Lock()
			d.refusedTokens[ownerKey] = resp
			d.mu.Unlock()
		}
		// The token counts as tried, so it is not sent again if this fails too; the connection is fine, so retries stays.
		a.authRetries, a.authFailure = 1, resp
		return true, nil
	}
	if repoKey := repositoryKey(a.origin, a.url, false); a.authFailure != nil && status < 400 && repoKey != "" {
		d.mu.Lock()
		d.publicRepositories[repoKey] = true
		d.mu.Unlock()
	}
	retry, err := d.authRetryNeeded(ctx, a, opts, resp)
	if err != nil {
		return false, err
	}
	if retry.Retry {
		a.storeAuth = retry.StoreAuth
		a.retries++
		a.authRetries++
		a.authFailure = nil
		return true, nil
	}
	if status >= 300 && status <= 399 && status != 304 && a.redirects < maxRedirects {
		location, err := d.redirectTarget(a, resp)
		if err != nil {
			return false, err
		}
		a.headers = StripCredentialHeaders(a.headers, a.url, location)
		a.url = location
		if origin := Origin(d.settings.GitLabDomains, location); origin != a.origin {
			// Another origin refused nothing, and gets its own credentials.
			a.origin, a.authFailure = origin, nil
		}
		a.redirects++
		return true, nil
	}
	if status >= 400 && status <= 599 {
		if delay, ok := statusRetry(a, opts, resp); ok {
			a.retries++
			suffix := ""
			if delay > 0 {
				suffix = fmt.Sprintf(" in %gs as requested by Retry-After", delay.Seconds())
			}
			d.writeError(ui.Debug, fmt.Sprintf("Retrying (%d) %s due to status code %d%s", a.retries, Sanitize(a.url), status, suffix))
			return true, d.delay(ctx, a, delay, status)
		}
		return false, failResponse(a, resp, statusFailureMessage(resp), warningsShown)
	}
	if a.storeAuth != false && a.storeAuth != nil && d.auth != nil {
		if err := d.auth.StoreAuth(ctx, a.origin, a.storeAuth); err != nil {
			return false, err
		}
	}
	if copyTo != "" {
		if err := os.Rename(PartialPath(copyTo), copyTo); err != nil {
			return false, err
		}
	}
	return false, nil
}

func (d *Downloader) authRetryNeeded(ctx context.Context, a *attempt, opts Options, resp *Response) (Retry, error) {
	if d.auth == nil {
		return Retry{}, nil
	}
	// The request failed without credentials too, so report why GitHub refused the token, unless the
	// repository is known to be public, as its 404s are then about the file or ref.
	if a.authFailure != nil && (resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 404) {
		d.mu.Lock()
		public := d.publicRepositories[repositoryKey(a.origin, a.url, false)]
		d.mu.Unlock()
		if resp.StatusCode != 404 || !public {
			resp = a.authFailure
		}
	}
	f := Failure{URL: a.url, Origin: a.origin, StatusCode: resp.StatusCode, Reason: resp.StatusMessage(), Headers: resp.Headers, RetryCount: a.authRetries, Body: resp.Body}
	if (resp.StatusCode == 401 || resp.StatusCode == 403) && !opts.NoAuthRetry {
		retry, err := d.auth.PromptIfNeeded(ctx, f)
		if err != nil || retry.Retry {
			return retry, err
		}
	}
	location, _ := resp.Header("location")
	contentType, _ := resp.Header("content-type")
	needsAuth := ""
	if a.origin == "bitbucket.org" && !IsPublicBitbucketDownload(a.url) && strings.HasSuffix(a.url, ".zip") &&
		!strings.HasSuffix(location, ".zip") && htmlContentType.MatchString(contentType) {
		needsAuth = "Bitbucket requires authentication and it was not provided"
	}
	if resp.StatusCode == 404 && slices.Contains(d.settings.GitLabDomains, a.origin) && strings.Contains(a.url, "archive.zip") {
		needsAuth = "GitLab requires authentication and it was not provided"
	}
	if needsAuth == "" {
		return Retry{}, nil
	}
	if !opts.NoAuthRetry {
		f.StatusCode, f.Reason, f.Headers, f.Body = 401, "", nil, nil
		retry, err := d.auth.PromptIfNeeded(ctx, f)
		if err != nil || retry.Retry {
			return retry, err
		}
	}
	return Retry{}, failResponse(a, resp, needsAuth, false)
}

var htmlContentType = lazyregexp.New(`^[tT][eE][xX][tT]/[hH][tT][mM][lL]\b`)

// retryWithoutAuthNeeded is CurlDownloader::isRetryWithoutAuthNeeded (ec0337d29): GitHub can refuse a
// token for a public repository, for example when its organization forbids classic tokens.
func (d *Downloader) retryWithoutAuthNeeded(a *attempt, opts Options, resp *Response) bool {
	if resp.StatusCode != 403 || opts.NoAuthRetry || a.authRetries != 0 || a.authFailure != nil ||
		!slices.Contains(d.settings.GitHubDomains, a.origin) || !a.authenticated {
		return false
	}
	// AuthHelper reports a rate limit or a missing SSO authorization. Secondary rate limits come with a
	// Retry-After and quota left; the token is not their cause either.
	remaining, _ := resp.Header("x-ratelimit-remaining")
	_, retryAfter := resp.Header("retry-after")
	sso, _ := resp.Header("x-github-sso")
	return remaining != "0" && !retryAfter && !ssoValueRequired.MatchString(sso)
}

var (
	ssoValueRequired  = lazyregexp.New(`^[rR][eE][qQ][uU][iI][rR][eE][dD]\b`)
	githubAPIRepoPath = lazyregexp.New(`^https?://[^/]+/(?:api/v3/)?repos/([^/]+)/([^/?]+)`)
)

// repositoryKey is CurlDownloader::getRepositoryKey: the repository a GitHub API URL is about, or its
// owner, or "" for other URLs.
func repositoryKey(origin, rawURL string, ownerOnly bool) string {
	m := githubAPIRepoPath.FindStringSubmatch(rawURL)
	if m == nil {
		return ""
	}
	key := origin + "/" + m[1]
	if !ownerOnly {
		key += "/" + m[2]
	}
	return strings.ToLower(key)
}

// redirectTarget is CurlDownloader::handleRedirect.
func (d *Downloader) redirectTarget(a *attempt, resp *Response) (string, error) {
	target := ""
	if location, ok := resp.Header("location"); ok {
		switch {
		case Scheme(location) != "" && Scheme(location) != "0":
			target = location
		case Host(location) != "" && Host(location) != "0":
			target = Scheme(a.url) + ":" + location
		case location[0] == '/':
			host := Host(a.url)
			pattern := regexp.MustCompile(`^(.+(?://|@)` + regexp.QuoteMeta(host) + `(?::\d+)?)(?:[/?].*)?\n?$`)
			target = a.url
			if m := pattern.FindStringSubmatchIndex(a.url); m != nil {
				target = a.url[:m[3]] + location
			}
		default:
			target = a.url
			if m := relativeBase.FindStringSubmatch(a.url); m != nil {
				target = m[1] + location
			}
		}
	}
	if target == "" || target == "0" {
		return "", &TransportError{Message: `The "` + Sanitize(a.url) + `" file could not be downloaded, got redirect without Location (` + resp.StatusMessage() + ")"}
	}
	if !IsAllowedRedirect(target) {
		return "", &TransportError{Message: `Could not follow the redirect to "` + Sanitize(target) + `" because only http and https redirects are supported.`}
	}
	d.writeError(ui.Debug, fmt.Sprintf("Following redirect (%d) %s", a.redirects+1, Sanitize(target)))
	return target, nil
}

var relativeBase = lazyregexp.New(`^(.+/)[^/?]*(?:\?.*)?\n?$`)

// statusRetry is isStatusCodeRetryNeeded: whether a 4xx or 5xx is retried, and after how long.
func statusRetry(a *attempt, opts Options, resp *Response) (time.Duration, bool) {
	if !opts.retryableMethod() || a.retries >= maxRetries {
		return 0, false
	}
	status := resp.StatusCode
	retryAfter, hasRetryAfter := retryAfterDelay(resp)
	byStatus := slices.Contains([]int{423, 425, 500, 502, 503, 504, 507, 510}, status) || (status == 400 && Host(a.url) == "codeload.github.com")
	byHeader := status == 429 && hasRetryAfter
	if !byStatus && !byHeader {
		return 0, false
	}
	if hasRetryAfter && retryAfter > maxRetryAfter {
		if !byStatus {
			return 0, false
		}
		hasRetryAfter = false
	}
	if hasRetryAfter && retryAfter > 0 {
		return time.Duration(retryAfter) * time.Second, true
	}
	return 0, true
}

var retryAfterSeconds = lazyregexp.New(`^\d{1,9}\n?$`)

// retryAfterDelay reads Retry-After as seconds or as one of the three HTTP date formats.
func retryAfterDelay(resp *Response) (int64, bool) {
	value, ok := resp.Header("retry-after")
	if !ok {
		return 0, false
	}
	if retryAfterSeconds.MatchString(value) {
		n, _ := strconv.ParseInt(strings.TrimSuffix(value, "\n"), 10, 64)
		return n, true
	}
	for _, layout := range []struct{ prefix, format string }{
		{", ", "02 Jan 2006 15:04:05 GMT"},
		{", ", "02-Jan-06 15:04:05 GMT"},
		{" ", "Jan _2 15:04:05 2006"},
	} {
		_, rest, found := strings.Cut(value, layout.prefix)
		if !found {
			continue
		}
		if at, err := time.Parse(layout.format, rest); err == nil {
			return max(0, at.Unix()-time.Now().Unix()), true
		}
	}
	return 0, false
}

func statusFailureMessage(resp *Response) string {
	message := resp.StatusMessage()
	if retryAfter, ok := retryAfterDelay(resp); ok && retryAfter > maxRetryAfter {
		message += fmt.Sprintf(", the server asked to retry in %ds which is longer than the %ds Pico is willing to wait, try again later", retryAfter, maxRetryAfter)
	}
	return message
}

func isJSONResponse(resp *Response) bool {
	contentType, _ := resp.Header("content-type")
	contentType = strings.ToLower(contentType)
	return contentType == "application/json" || contentType == "application/json; charset=utf-8"
}

func failResponse(a *attempt, resp *Response, message string, warningsShown bool) error {
	details := ""
	if !warningsShown && isJSONResponse(resp) {
		body := resp.Body
		details = ":" + "\n" + string(body[:min(200, len(body))])
		if len(body) > 200 {
			details += "..."
		}
	}
	return &TransportError{
		Message:    `The "` + Sanitize(a.url) + `" file could not be downloaded (` + message + ")" + details,
		StatusCode: resp.StatusCode,
		Headers:    resp.Headers,
		Body:       resp.Body,
	}
}

// delay waits before a retry. A Retry-After puts the whole origin on hold, as Composer does.
func (d *Downloader) delay(ctx context.Context, a *attempt, retryAfter time.Duration, status int) error {
	var wait time.Duration
	switch {
	case retryAfter > 0:
		wait = retryAfter
		d.holdOrigin(a.origin, retryAfter, status)
	case a.retries >= 3:
		wait = 500 * time.Millisecond
	case a.retries >= 2:
		wait = 100 * time.Millisecond
	}
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *Downloader) holdOrigin(origin string, wait time.Duration, status int) {
	d.mu.Lock()
	now := time.Now()
	until := now.Add(wait)
	h := d.holds[origin]
	if h == nil || !h.until.After(now) {
		h = &hold{until: until, statusCode: status}
		d.holds[origin] = h
	} else if until.After(h.until) {
		h.until = until
	}
	announce := !h.announced
	h.announced = true
	reason := "responded with status code " + strconv.Itoa(h.statusCode)
	if h.statusCode == 429 {
		reason = "is rate limiting requests"
	}
	seconds := int(math.Ceil(h.until.Sub(now).Seconds()))
	d.mu.Unlock()
	if announce {
		d.notify(ui.Normal, ui.Warning(fmt.Sprintf("<warning>%s %s, waiting %ds before retrying</warning>", origin, reason, seconds),
			ui.Escape(origin+" "+reason), fmt.Sprintf("Pico retries in %d s.", seconds)))
	}
}

// waitForOrigin blocks while origin is on hold after a Retry-After.
func (d *Downloader) waitForOrigin(ctx context.Context, origin string) error {
	for {
		d.mu.Lock()
		h := d.holds[origin]
		var wait time.Duration
		if h != nil {
			wait = time.Until(h.until)
		}
		d.mu.Unlock()
		if wait <= 0 {
			return nil
		}
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
	}
}

var packagistHashedProvider = lazyregexp.New(`^http://(repo\.)?packagist\.org/p/`)

// send makes one HTTP request. It returns a failure for errors that may be retried.
func (d *Downloader) send(ctx context.Context, a *attempt, opts Options, copyTo string) (*Response, *failure, error) {
	if !packagistHashedProvider.MatchString(a.url) || (!strings.Contains(a.url, "$") && !strings.Contains(a.url, "%24")) {
		if err := d.ProhibitURL(a.url, opts.SSL); err != nil {
			return nil, nil, err
		}
	}
	if opts.PreventURLAccess != nil && opts.PreventURLAccess(a.url) {
		return nil, nil, &TransportError{Message: `Access to "` + Sanitize(a.url) + `" is blocked.`}
	}
	hostKey := tlsHostKey(a.url)
	d.mu.Lock()
	distrusted := d.distrusted[hostKey]
	d.mu.Unlock()
	if hostKey != "" && distrusted != "" {
		return nil, nil, distrustError(a.url, distrusted)
	}

	headers := slices.DeleteFunc(slices.Clone(a.headers), func(h string) bool { return h == "Connection: close" })
	ssl := opts.SSL
	// GitHub refused the token for another repository of this owner, so save a request by trying without it first.
	if ownerKey := repositoryKey(a.origin, a.url, true); a.authRetries == 0 && !opts.NoAuthRetry && ownerKey != "" && a.authFailure == nil {
		d.mu.Lock()
		a.authFailure = d.refusedTokens[ownerKey]
		d.mu.Unlock()
	}
	a.authenticated = false
	if d.auth != nil && a.authFailure == nil {
		applied := d.auth.Apply(a.origin, a.url)
		a.authenticated = len(applied.Headers) > 0 || applied.ClientCert != nil
		headers = append(headers, applied.Headers...)
		if applied.ClientCert != nil {
			ssl.LocalCert = applied.ClientCert["local_cert"]
			ssl.LocalPK = applied.ClientCert["local_pk"]
			ssl.Passphrase = applied.ClientCert["passphrase"]
		}
	}
	if !slices.ContainsFunc(headers, func(h string) bool { return strings.Contains(strings.ToLower(h), "user-agent") }) && d.settings.UserAgent != "" {
		headers = append(headers, "User-Agent: "+d.settings.UserAgent)
	}

	proxy, err := d.proxies.For(a.url)
	if err != nil {
		return nil, nil, err
	}
	if a.redirects == 0 && a.retries == 0 && a.authRetries == 0 {
		status := ""
		if proxy != nil && proxy.Status != "" {
			status = " using proxy (" + proxy.Status + ")"
		}
		ifModified := ""
		if strings.Contains(strings.ToLower(strings.Join(headers, ",")), "if-modified-since:") {
			ifModified = " if modified"
		}
		d.writeError(ui.Debug, "Downloading "+Sanitize(a.url)+status+ifModified)
	}

	transport, err := d.transport(transportKey{ssl: ssl, ipResolve: a.ipResolve, checkIP: opts.PreventIPAccess != nil, files: copyTo != ""})
	if err != nil {
		return nil, nil, err
	}
	timeout := requestTimeout
	if opts.Timeout > 0 {
		timeout = opts.Timeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stall := newStallWatch(d.settings.StallTimeout, cancel)
	defer stall.stop()
	if opts.PreventIPAccess != nil {
		ctx = context.WithValue(ctx, ipCheckKey{}, ipCheck{url: a.url, prevent: opts.PreventIPAccess})
	}

	method := opts.Method
	if method == "" {
		method = http.MethodGet
	}
	var body io.Reader
	if opts.Body != nil {
		body = strings.NewReader(string(opts.Body))
	}
	req, err := http.NewRequestWithContext(ctx, method, a.url, body)
	if err != nil {
		return nil, nil, &TransportError{Message: "Could not download " + Sanitize(a.url) + ": " + Sanitize(err.Error())}
	}
	for _, header := range headers {
		name, value, ok := strings.Cut(header, ":")
		if !ok {
			continue
		}
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if strings.EqualFold(name, "host") {
			req.Host = value
			continue
		}
		req.Header.Add(name, value)
	}
	if proxy != nil && proxy.URL != nil {
		req = req.WithContext(context.WithValue(req.Context(), proxyKey{}, proxy))
		if proxy.Authorization != "" && req.URL.Scheme == "http" {
			req.Header.Set("Proxy-Authorization", proxy.Authorization)
		}
	}

	httpResp, err := transport.RoundTrip(req)
	if distrusted := (distrustedCert{}); errors.As(err, &distrusted) {
		d.mu.Lock()
		d.distrusted[hostKey] = distrusted.name
		d.mu.Unlock()
		return nil, nil, distrustError(a.url, distrusted.name)
	}
	if err != nil {
		return nil, d.classify(a, err, stall), nil
	}
	defer func() { _ = httpResp.Body.Close() }()
	stall.progress()

	resp := &Response{URL: a.url, StatusCode: httpResp.StatusCode, Headers: headerLines(httpResp)}
	if opts.MaxFileSize > 0 && httpResp.ContentLength > opts.MaxFileSize {
		return nil, nil, &TransportError{Message: fmt.Sprintf("Maximum allowed download size reached. Content-length header indicates %d bytes. Allowed %d bytes for %s", httpResp.ContentLength, opts.MaxFileSize, Sanitize(a.url)), MaxFileSizeExceeded: true}
	}
	reader := io.Reader(stallReader{httpResp.Body, stall})
	if copyTo != "" && resp.StatusCode < 300 {
		if opts.MaxFileSize > 0 {
			reader = io.LimitReader(reader, opts.MaxFileSize+1)
		}
		written, err := writeFile(PartialPath(copyTo), reader)
		if err == nil && opts.MaxFileSize > 0 && written > opts.MaxFileSize {
			_ = os.Remove(PartialPath(copyTo))
			return nil, nil, &TransportError{Message: fmt.Sprintf("Maximum allowed download size reached. Downloaded %d of allowed %d bytes for %s", written, opts.MaxFileSize, Sanitize(a.url)), MaxFileSizeExceeded: true}
		}
		if err != nil {
			_ = os.Remove(PartialPath(copyTo))
			if fail := d.classify(a, err, stall); fail.retryable || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, fail, nil
			}
			return nil, nil, &TransportError{Message: `The "` + Sanitize(a.url) + `" file could not be written to ` + copyTo + ": " + err.Error()}
		}
		d.writeError(ui.Debug, fmt.Sprintf("[%d] %s", resp.StatusCode, Sanitize(a.url)))
		return resp, nil, nil
	}
	if opts.MaxFileSize > 0 {
		reader = io.LimitReader(reader, opts.MaxFileSize)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, d.classify(a, err, stall), nil
	}
	if opts.MaxFileSize > 0 && int64(len(data)) >= opts.MaxFileSize {
		return nil, nil, &TransportError{Message: fmt.Sprintf("Maximum allowed download size reached. Downloaded %d of allowed %d bytes for %s", len(data), opts.MaxFileSize, Sanitize(a.url))}
	}
	resp.Body = data
	d.writeError(ui.Debug, fmt.Sprintf("[%d] %s", resp.StatusCode, Sanitize(a.url)))
	return resp, nil, nil
}

func writeFile(path string, r io.Reader) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return 0, err
	}
	f, err := os.Create(path)
	if err != nil {
		return 0, err
	}
	written, err := io.Copy(f, r)
	if err != nil {
		_ = f.Close()
		return written, err
	}
	return written, f.Close()
}

// headerLines turns a response into curl's header lines: the status line, then each header.
func headerLines(resp *http.Response) []string {
	proto := "HTTP/" + strconv.Itoa(resp.ProtoMajor)
	status := proto + " " + strconv.Itoa(resp.StatusCode)
	if resp.ProtoMajor == 1 {
		status = fmt.Sprintf("HTTP/%d.%d %s", resp.ProtoMajor, resp.ProtoMinor, resp.Status)
	}
	lines := []string{status}
	names := make([]string, 0, len(resp.Header))
	for name := range resp.Header {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		for _, value := range resp.Header[name] {
			lines = append(lines, name+": "+value)
		}
	}
	return lines
}

// classify turns a transport error into a failure, marking those Composer retries.
func (d *Downloader) classify(a *attempt, err error, stall *stallWatch) *failure {
	reason := Sanitize(err.Error())
	f := &failure{}
	var dnsErr *net.DNSError
	var opErr *net.OpError
	switch {
	case stall.fired():
		reason = fmt.Sprintf("Operation too slow. Less than 1 bytes/sec transferred the last %d seconds (if the server is merely slow to respond, set COMPOSER_HTTP_STALL_TIMEOUT to a higher number of seconds, or 0 to disable this check)", int(d.settings.StallTimeout.Seconds()))
	case errors.As(err, &dnsErr):
		reason = "Could not resolve host: " + dnsErr.Name
		f.retryable = true
	case errors.Is(err, syscall.ECONNREFUSED):
		f.retryable, f.refused = true, true
	case errors.Is(err, syscall.ECONNRESET):
		reason = "Connection reset by peer: " + reason
		f.retryable = true
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded):
		f.retryable = true
	case errors.As(err, &opErr) && opErr.Op == "dial":
		f.retryable, f.refused = true, true
	case strings.Contains(err.Error(), "http2:") || errors.Is(err, io.ErrUnexpectedEOF):
		f.retryable = true
	}
	var blocked *TransportError
	if errors.As(err, &blocked) {
		f.err, f.retryable = blocked, false
		return f
	}
	f.err = &TransportError{Message: "Could not download " + Sanitize(a.url) + ": " + reason}
	return f
}

// MarkWarned records host as already warned about plain http, as prohibitUrlByConfig with a NullIO does.
func (d *Downloader) MarkWarned(host string) {
	d.mu.Lock()
	d.warnedHosts[host] = true
	d.mu.Unlock()
}

// ProhibitURL is Config::prohibitUrlByConfig: with secure-http on, http, git, ftp and svn URLs fail.
// With it off, Pico warns once per host, and also warns about disabled peer verification.
func (d *Downloader) ProhibitURL(rawURL string, ssl SSLOptions) error {
	checked := rawURL
	for {
		m := transportPrefix.FindStringSubmatch(checked)
		if m == nil {
			break
		}
		checked = m[1]
	}
	m := urlScheme.FindStringSubmatch(checked)
	if m == nil {
		return nil
	}
	scheme := strings.ToLower(m[1])
	host := Host(checked)
	u := hasURLHost(checked)
	if slices.Contains([]string{"http", "git", "ftp", "svn"}, scheme) {
		if d.settings.SecureHTTP {
			if scheme == "svn" {
				if slices.Contains(d.settings.SecureSVNDomains, host) {
					return nil
				}
				return &TransportError{Message: "Your configuration does not allow connections to " + Sanitize(rawURL) + ". See https://getcomposer.org/doc/06-config.md#secure-svn-domains for details."}
			}
			return &TransportError{Message: "Your configuration does not allow connections to " + Sanitize(rawURL) + ". See https://getcomposer.org/doc/06-config.md#secure-http for details."}
		}
		if u {
			d.mu.Lock()
			warned := d.warnedHosts[host]
			d.warnedHosts[host] = true
			d.mu.Unlock()
			if !warned {
				d.notify(ui.Normal, ui.Warning("<warning>Warning: Accessing "+host+" over "+scheme+" which is an insecure protocol.</warning>",
					ui.Escape(host+" uses plain "+scheme), "Anyone on the network can read or change what Pico downloads from it."))
			}
		}
	}
	if !u {
		return nil
	}
	warning := ""
	if ssl.VerifyPeer != nil && !*ssl.VerifyPeer {
		warning = "verify_peer"
	}
	if ssl.VerifyPeerName != nil && !*ssl.VerifyPeerName {
		if warning == "" {
			warning = "verify_peer_name"
		} else {
			warning += " and verify_peer_name"
		}
	}
	if warning == "" {
		return nil
	}
	d.mu.Lock()
	warned := d.warnedTLS[host]
	d.warnedTLS[host] = true
	d.mu.Unlock()
	if !warned {
		d.notify(ui.Normal, ui.Warning("<warning>Warning: Accessing "+host+" with "+warning+" disabled.</warning>",
			ui.Escape(host+" isn't verified"), ui.Escape(warning+" is off, so Pico can't confirm it's talking to "+host+".")))
	}
	return nil
}

// urlHost reports whether parse_url finds a host, which Composer needs before it warns.
func hasURLHost(rawURL string) bool {
	u := phpurl.Parse(rawURL)
	return u != nil && u.Host != nil
}

var (
	transportPrefix = lazyregexp.New(`^[a-zA-Z][a-zA-Z0-9+.-]*::(.+)\n?$`)
	urlScheme       = lazyregexp.New(`^([a-zA-Z][a-zA-Z0-9+.-]*)://`)
)

// distrustedCert is the handshake error for a chain with a distrusted certificate.
type distrustedCert struct{ name string }

func (e distrustedCert) Error() string { return "distrusted certificate " + e.name }

// SecurityError is Composer's SecurityException.
type SecurityError struct{ Message string }

func (e *SecurityError) Error() string { return e.Message }

func (e *SecurityError) Card() ui.Card {
	return ui.Card{Tone: ui.ToneError, Title: "Untrusted TLS certificate", Body: []string{ui.Escape(e.Message)}}
}

func distrustError(rawURL, name string) error {
	return &SecurityError{Message: `The TLS certificate chain presented for "` + Sanitize(rawURL) + `" contains the distrusted certificate "` + name + `", this may be a man-in-the-middle attack. The request was aborted before it was sent.`}
}

// tlsHostKey is TlsChainDenylist::getHostKey.
func tlsHostKey(rawURL string) string {
	if len(rawURL) < 8 || !strings.EqualFold(rawURL[:8], "https://") {
		return ""
	}
	u := phpurl.Parse(rawURL)
	if u == nil || u.Host == nil {
		return ""
	}
	port := 443
	if u.HasPort {
		port = u.Port
	}
	return strings.ToLower(*u.Host) + ":" + strconv.Itoa(port)
}

// distrustedSPKI is composer/ca-bundle 1.6.1's list of distrusted intermediates, by SPKI SHA-256.
var distrustedSPKI = map[string]string{
	"e0254c7fcdc265e2f0f8a428dabb75ab4ae039b4872d62f5ee57f0877d5a8a41": "EM EV TLS CA - G3B",
	"43bffa19d6ef651451f6841e019931e96f6f2eaeff28ab4b6f1ce4576de2717b": "EM OV TLS CA - G3B",
	"ebed6475c2c2d80fcb199f3fe8dd6e6b3ce60b77eb15d4e42c3dec0c6f5b5105": "EM DV TLS CA - G3B",
	"5c0660a2b164910d8ff589c18e14552e9e0ec237dcefe2cb736d41a4811f81a0": "EM EV TLS CA - G3C",
	"63ecefee431d49523bc1136c4e72d0206a477086caf606cd5cf025686c109cf8": "EM OV TLS CA - G3C",
	"49dd353dc2b919a3770645117d0e60c16115e7d1bc259eefe734b00ea434fe5f": "EM DV TLS CA - G3C",
	"ec4ffa1ad0ac88081314b7aaffef6a91f97cd57291bb5ba686c5415f5eb4f6b6": "EM OV CS CA - G3B",
	"92c063d67e8f14db71d288e11266ffdaf69cbf115f7bab14f3bc2f68d25e0e30": "EM OV CS CA - G3C",
}

type ipCheckKey struct{}

type ipCheck struct {
	url     string
	prevent func(string) bool
}

type proxyKey struct{}

// transport returns the shared transport for one combination of TLS and connection settings.
func (d *Downloader) transport(key transportKey) (*http.Transport, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if t, ok := d.transports[key]; ok {
		return t, nil
	}
	tlsConfig, err := d.tlsConfig(key.ssl)
	if err != nil {
		return nil, err
	}
	network := "tcp"
	switch key.ipResolve {
	case 4:
		network = "tcp4"
	case 6:
		network = "tcp6"
	}
	dialer := &net.Dialer{Timeout: connectTimout, KeepAlive: 30 * time.Second}
	t := &http.Transport{
		Proxy: func(req *http.Request) (*url.URL, error) {
			if p, ok := req.Context().Value(proxyKey{}).(*Proxy); ok {
				return p.URL, nil
			}
			return nil, nil
		},
		GetProxyConnectHeader: func(ctx context.Context, _ *url.URL, _ string) (http.Header, error) {
			if p, ok := ctx.Value(proxyKey{}).(*Proxy); ok && p.Authorization != "" {
				return http.Header{"Proxy-Authorization": {p.Authorization}}, nil
			}
			return nil, nil
		},
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			if check, ok := ctx.Value(ipCheckKey{}).(ipCheck); ok {
				ip, _, _ := net.SplitHostPort(conn.RemoteAddr().String())
				if check.prevent(ip) {
					_ = conn.Close()
					return nil, &TransportError{Message: fmt.Sprintf(`IP "%s" is blocked for "%s".`, ip, Sanitize(check.url))}
				}
			}
			return conn, nil
		},
		TLSClientConfig:       tlsConfig,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxConnsPerHost:       8,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   connectTimout,
		ExpectContinueTimeout: time.Second,
		// A connection checked against an IP block list is not reused for another request.
		DisableKeepAlives: key.checkIP,
	}
	if key.files {
		// One HTTP/2 connection carrying every archive was 8% slower and stalled more than a connection each.
		t.ForceAttemptHTTP2 = false
		t.MaxConnsPerHost, t.MaxIdleConnsPerHost = d.settings.MaxJobs, d.settings.MaxJobs
	}
	d.transports[key] = t
	return t, nil
}

func (d *Downloader) tlsConfig(ssl SSLOptions) (*tls.Config, error) {
	config := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: d.tlsDefaults.roots}
	if ssl.CAFile != "" || ssl.CAPath != "" {
		roots, err := loadRoots(ssl.CAFile, ssl.CAPath)
		if err != nil {
			return nil, err
		}
		config.RootCAs = roots
	}
	if ssl.LocalCert != "" {
		cert, err := loadClientCert(ssl)
		if err != nil {
			return nil, err
		}
		config.Certificates = []tls.Certificate{cert}
	}
	verifyPeer := ssl.VerifyPeer == nil || *ssl.VerifyPeer
	verifyName := ssl.VerifyPeerName == nil || *ssl.VerifyPeerName
	roots := config.RootCAs
	if !verifyPeer || !verifyName {
		// Go checks the chain and the name together, so either setting turned off means checking by hand.
		config.InsecureSkipVerify = true
	}
	config.VerifyConnection = func(cs tls.ConnectionState) error {
		if !verifyPeer || !verifyName {
			if err := verifyChain(cs, roots, verifyPeer, verifyName); err != nil {
				return err
			}
		}
		for _, cert := range cs.PeerCertificates {
			sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
			if name, ok := distrustedSPKI[hex.EncodeToString(sum[:])]; ok {
				return distrustedCert{name}
			}
		}
		return nil
	}
	return config, nil
}

func verifyChain(cs tls.ConnectionState, roots *x509.CertPool, verifyPeer, verifyName bool) error {
	if !verifyPeer || len(cs.PeerCertificates) == 0 {
		return nil
	}
	opts := x509.VerifyOptions{Roots: roots, Intermediates: x509.NewCertPool()}
	for _, cert := range cs.PeerCertificates[1:] {
		opts.Intermediates.AddCert(cert)
	}
	if verifyName {
		opts.DNSName = cs.ServerName
	}
	_, err := cs.PeerCertificates[0].Verify(opts)
	return err
}

// loadClientCert reads local_cert, with the key in local_pk or in the same file, decrypting with passphrase.
func loadClientCert(ssl SSLOptions) (tls.Certificate, error) {
	certPEM, err := os.ReadFile(ssl.LocalCert)
	if err != nil {
		return tls.Certificate{}, err
	}
	keyPEM := certPEM
	if ssl.LocalPK != "" {
		if keyPEM, err = os.ReadFile(ssl.LocalPK); err != nil {
			return tls.Certificate{}, err
		}
	}
	if ssl.Passphrase != "" {
		keyPEM = decryptPEM(keyPEM, ssl.Passphrase)
	}
	return tls.X509KeyPair(certPEM, keyPEM)
}

// decryptPEM decrypts legacy encrypted PEM keys; other blocks pass through unchanged.
func decryptPEM(data []byte, passphrase string) []byte {
	var out []byte
	for {
		block, rest := pem.Decode(data)
		if block == nil {
			return out
		}
		//nolint:staticcheck // Legacy PEM encryption is what PHP's local_pk with a passphrase supports.
		if x509.IsEncryptedPEMBlock(block) {
			//nolint:staticcheck // See above.
			if der, err := x509.DecryptPEMBlock(block, []byte(passphrase)); err == nil {
				block = &pem.Block{Type: block.Type, Bytes: der}
			}
		}
		out = append(out, pem.EncodeToMemory(block)...)
		data = rest
	}
}

// OutputWarnings is ResponseWarnings::output: repository warnings and notices for this Composer version.
func (d *Downloader) OutputWarnings(rawURL string, data any) bool {
	return outputWarnings(d, rawURL, data)
}

// Auth is the credential store the downloader authenticates with.
func (d *Downloader) Auth() *Auth { return d.auth }
