package transport

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpurl"
	"github.com/WendellAdriel/pico/internal/ui"
)

// IO is the part of the terminal that requests and credential prompts use.
type IO interface {
	Interactive() bool
	WriteErrorAt(v ui.Verbosity, message string)
	Ask(ctx context.Context, q ui.Question, fallback string) (string, error)
	Choose(ctx context.Context, q ui.Question, fallback string) (string, error)
	AskSecret(ctx context.Context, q ui.Question) (string, error)
	Confirm(ctx context.Context, q ui.Question, fallback bool) (bool, error)
}

// TerminalIO adapts ui.IO to IO.
type TerminalIO struct{ *ui.IO }

// Interactive reports whether Pico may prompt.
func (t TerminalIO) Interactive() bool { return t.IO.Interactive }

// ErrorsDecorated reports whether error output shows colors.
func (t TerminalIO) ErrorsDecorated() bool { return t.ErrDecorated }

// BitbucketTokenURL is Bitbucket::OAUTH2_ACCESS_TOKEN_URL.
const BitbucketTokenURL = "https://bitbucket.org/site/oauth2/access_token" // #nosec G101 -- an endpoint, not a credential.

var (
	gitlabRegistryPath = lazyregexp.New(`/[aA][pP][iI]/[vV]4/(?:[gG][rR][oO][uU][pP]/[^/]+/-|[pP][rR][oO][jJ][eE][cC][tT][sS]/[^/]+)/[pP][aA][cC][kK][aA][gG][eE][sS]/[cC][oO][mM][pP][oO][sS][eE][rR](?:/|\n?$)`)
	githubAPIURL       = lazyregexp.New(`^https?://api\.github\.com/`)
	// safeHeader is the allowlist a redirect to another origin keeps (Composer #13384, after 2.11.4).
	safeHeader         = lazyregexp.New(`^[\s\v]*(?:[aA][cC][cC][eE][pP][tT]|[aA][cC][cC][eE][pP][tT]\-[eE][nN][cC][oO][dD][iI][nN][gG]|[aA][cC][cC][eE][pP][tT]\-[lL][aA][nN][gG][uU][aA][gG][eE]|[cC][oO][nN][nN][eE][cC][tT][iI][oO][nN]|[cC][oO][nN][tT][eE][nN][tT]\-[tT][yY][pP][eE]|[iI][fF]\-[mM][oO][dD][iI][fF][iI][eE][dD]\-[sS][iI][nN][cC][eE]|[iI][fF]\-[nN][oO][nN][eE]\-[mM][aA][tT][cC][hH]|[pP][rR][oO][xX][yY]\-[aA][uU][tT][hH][oO][rR][iI][zZ][aA][tT][iI][oO][nN]|[uU][sS][eE][rR]\-[aA][gG][eE][nN][tT])[\s\v]*:`)
	ratelimitRemaining = lazyregexp.New(`^[xX]-[rR][aA][tT][eE][lL][iI][mM][iI][tT]-[rR][eE][mM][aA][iI][nN][iI][nN][gG]: *0\n?$`)
	ssoRequired        = lazyregexp.New(`^[xX]-[gG][iI][tT][hH][uU][bB]-[sS][sS][oO]: [rR][eE][qQ][uU][iI][rR][eE][dD]`)
	ssoURL             = lazyregexp.New(`\burl=([^\s\v;]+)`)
	portSuffix         = lazyregexp.New(`:\d+`)
)

// Auth holds the credentials Composer's IO keeps per origin and ports AuthHelper and the GitHub,
// GitLab and Bitbucket helpers it calls. It is safe for concurrent use.
type Auth struct {
	config *composerconfig.Config
	io     IO
	// GitConfig reads a git config value, such as github.accesstoken; nil runs git.
	GitConfig func(ctx context.Context, key string) (string, bool)
	// Now is the clock for token expiry; nil uses time.Now.
	Now func() time.Time

	mu             sync.Mutex
	creds          composerconfig.Authentications
	displayed      map[string]string
	warnedHeaders  map[string]bool
	bitbucketRetry map[string]bool
	// bitbucketToken is the access token the last Bitbucket consumer exchange returned.
	bitbucketToken string
	// prompt serializes credential prompts and token requests, as Composer handles one at a time.
	prompt sync.Mutex
	// downloader sends the token checks that interactive prompts make.
	downloader *Downloader
}

// Credentials are what Composer stores per origin: a user name and an optional password.
type Credentials = composerconfig.Credentials

// NewAuth starts from the credentials loaded from auth.json, config and COMPOSER_AUTH.
func NewAuth(config *composerconfig.Config, io IO, creds composerconfig.Authentications) *Auth {
	a := &Auth{
		config:         config,
		io:             io,
		creds:          composerconfig.Authentications{},
		displayed:      map[string]string{},
		warnedHeaders:  map[string]bool{},
		bitbucketRetry: map[string]bool{},
	}
	for origin, c := range creds {
		a.creds[origin] = c
	}
	return a
}

// Has reports whether credentials are set for origin.
func (a *Auth) Has(origin string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.creds[origin]
	return ok
}

// Get returns the credentials for origin.
func (a *Auth) Get(origin string) (Credentials, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c, ok := a.creds[origin]
	return c, ok
}

// Set stores credentials for origin, as IOInterface::setAuthentication does.
func (a *Auth) Set(origin, username string, password *string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.creds[origin] = Credentials{Username: username, Password: password}
}

func (a *Auth) set(origin, username, password string) {
	a.Set(origin, username, &password)
}

func (a *Auth) notify(v ui.Verbosity, n ui.Notice) {
	if a.io != nil {
		ui.Report(a.io, v, n)
	}
}

func (a *Auth) writeError(v ui.Verbosity, message string) {
	if a.io != nil {
		a.io.WriteErrorAt(v, message)
	}
}

func (a *Auth) interactive() bool {
	return a.io != nil && a.io.Interactive()
}

func (a *Auth) strings(key string) []string {
	v, _ := a.config.Get(key, 0)
	arr, _ := v.(*phpjson.Array)
	var out []string
	if arr != nil {
		for _, item := range arr.Values() {
			out = append(out, phpjson.ToString(item))
		}
	}
	return out
}

func (a *Auth) gitConfig(ctx context.Context, key string) (string, bool) {
	if a.GitConfig != nil {
		return a.GitConfig(ctx, key)
	}
	out, err := exec.CommandContext(ctx, "git", "config", key).Output() // #nosec G204 -- fixed git config keys.
	if err != nil {
		return "", false
	}
	return string(out), true
}

func (a *Auth) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// FindOrigin is AuthHelper::findAuthOrigin: api.github.com and api.bitbucket.org also use the
// credentials of their main host.
func (a *Auth) FindOrigin(origin string) (string, bool) {
	if a.Has(origin) {
		return origin, true
	}
	if origin == "api.bitbucket.org" || origin == "api.github.com" {
		canonical := strings.Replace(origin, "api.", "", 1)
		if a.Has(canonical) {
			return canonical, true
		}
	}
	return "", false
}

// RequestAuth is what credentials add to one request.
type RequestAuth struct {
	Headers []string
	// ClientCert holds local_cert, local_pk and passphrase for a client certificate.
	ClientCert map[string]string
}

// Apply is AuthHelper::addAuthenticationOptions: the headers or client certificate for url.
func (a *Auth) Apply(origin, url string) RequestAuth {
	var out RequestAuth
	authOrigin, ok := a.FindOrigin(origin)
	if !ok {
		return out
	}
	creds, _ := a.Get(authOrigin)
	message := a.apply(&out, authOrigin, url, creds)
	if message != "" {
		a.mu.Lock()
		shown := a.displayed[authOrigin] == message
		a.displayed[authOrigin] = message
		a.mu.Unlock()
		if !shown {
			a.writeError(ui.Debug, message)
		}
	}
	return out
}

func password(c Credentials) string {
	if c.Password == nil {
		return ""
	}
	return *c.Password
}

func passwordIs(c Credentials, values ...string) bool {
	return c.Password != nil && slices.Contains(values, *c.Password)
}

func (a *Auth) apply(out *RequestAuth, origin, url string, creds Credentials) string {
	switch {
	case passwordIs(creds, "bearer"):
		out.Headers = append(out.Headers, "Authorization: Bearer "+creds.Username)
		return "Using Bearer token authentication"
	case passwordIs(creds, "custom-headers"):
		return a.customHeaders(out, origin, creds.Username)
	case origin == "github.com" && passwordIs(creds, "x-oauth-basic"):
		if !githubAPIURL.MatchString(url) {
			return ""
		}
		out.Headers = append(out.Headers, "Authorization: token "+creds.Username)
		return "Using GitHub token authentication"
	case hasGitLabTokenMarker(creds) && slices.Contains(a.strings("gitlab-domains"), origin):
		return gitlabAuthentication(out, url, creds)
	case origin == "bitbucket.org" && url != BitbucketTokenURL && creds.Username == "x-token-auth":
		if IsPublicBitbucketDownload(url) {
			return ""
		}
		out.Headers = append(out.Headers, "Authorization: Bearer "+password(creds))
		return "Using Bitbucket OAuth token authentication"
	case creds.Username == "client-certificate":
		var cert map[string]string
		_ = json.Unmarshal([]byte(password(creds)), &cert)
		out.ClientCert = cert
		return "Using SSL client certificate"
	}
	out.Headers = append(out.Headers, "Authorization: Basic "+base64.StdEncoding.EncodeToString([]byte(creds.Username+":"+password(creds))))
	return `Using HTTP basic authentication with username "` + SanitizeUsername(creds.Username) + `"`
}

func (a *Auth) customHeaders(out *RequestAuth, origin, encoded string) string {
	decoded, _ := phpjson.DecodeString(encoded, true)
	list, valid := decoded.(*phpjson.Array)
	var headers []string
	for _, value := range list.Values() {
		header, ok := value.(string)
		if !ok {
			valid = false
			break
		}
		headers = append(headers, header)
	}
	if !valid {
		a.mu.Lock()
		warned := a.warnedHeaders[origin]
		a.warnedHeaders[origin] = true
		a.mu.Unlock()
		if !warned {
			a.notify(ui.Normal, ui.Warning("<warning>Ignoring custom-headers authentication for "+origin+" as it is not a list of header strings</warning>",
				ui.Escape("Custom headers for "+origin+" are ignored"), "custom-headers must be a list of header strings."))
		}
		return ""
	}
	out.Headers = append(out.Headers, headers...)
	return "Using custom HTTP headers for authentication"
}

func hasGitLabTokenMarker(c Credentials) bool {
	return c.Username == "gitlab-ci-token" || passwordIs(c, "gitlab-ci-token", "oauth2", "private-token")
}

func gitlabAuthentication(out *RequestAuth, url string, c Credentials) string {
	if c.Username == "gitlab-ci-token" || passwordIs(c, "gitlab-ci-token") {
		jobToken := password(c)
		if passwordIs(c, "gitlab-ci-token") {
			jobToken = c.Username
		}
		path := ""
		if u := phpurl.Parse(url); u != nil && u.Path != nil {
			path = *u.Path
		}
		if gitlabRegistryPath.MatchString(path) {
			out.Headers = append(out.Headers, "Authorization: Basic "+base64.StdEncoding.EncodeToString([]byte("gitlab-ci-token:"+jobToken)))
			return `Using HTTP basic authentication with username "gitlab-ci-token"`
		}
		out.Headers = append(out.Headers, "JOB-TOKEN: "+jobToken)
		return "Using GitLab CI job token authentication"
	}
	if passwordIs(c, "oauth2") {
		out.Headers = append(out.Headers, "Authorization: Bearer "+c.Username)
		return "Using GitLab OAuth token authentication"
	}
	out.Headers = append(out.Headers, "PRIVATE-TOKEN: "+c.Username)
	return "Using GitLab private token authentication"
}

// IsPublicBitbucketDownload is AuthHelper::isPublicBitBucketDownload.
func IsPublicBitbucketDownload(url string) bool {
	u := phpurl.Parse(url)
	if u == nil || u.Host == nil || !strings.Contains(*u.Host, "bitbucket.org") {
		return true
	}
	path := ""
	if u.Path != nil {
		path = *u.Path
	}
	parts := strings.Split(path, "/")
	return len(parts) >= 4 && parts[3] == "downloads"
}

// StripCredentialHeaders is AuthHelper::stripCredentialHeadersOnRedirect as Composer #13384 changed it
// after 2.11.4: a redirect to another origin keeps only a known safe set of headers, since a custom header
// such as X-Api-Key can carry credentials. Proxy-Authorization stays, as the proxy doesn't change.
func StripCredentialHeaders(headers []string, fromURL, toURL string) []string {
	if redirectOrigin(fromURL) == redirectOrigin(toURL) {
		return headers
	}
	var kept []string
	for _, header := range headers {
		if safeHeader.MatchString(header) {
			kept = append(kept, header)
		}
	}
	return kept
}

func redirectOrigin(rawURL string) string {
	u := phpurl.Parse(rawURL)
	scheme, host, port := "", "", ""
	if u != nil {
		if u.Scheme != nil {
			scheme = strings.ToLower(*u.Scheme)
		}
		if u.Host != nil {
			host = strings.ToLower(*u.Host)
		}
		if u.HasPort {
			port = strconv.Itoa(u.Port)
		}
	}
	if port == "" {
		switch scheme {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	return scheme + "://" + host + ":" + port
}

// Retry is the outcome of PromptIfNeeded.
type Retry struct {
	Retry bool
	// StoreAuth is the store-auths setting to apply after the retried request succeeds: false, true or "prompt".
	StoreAuth any
}

// Failure describes a response that may need credentials.
type Failure struct {
	URL        string
	Origin     string
	StatusCode int
	Reason     string
	Headers    []string
	RetryCount int
	Body       []byte
}

// PromptIfNeeded is AuthHelper::promptAuthIfNeeded.
func (a *Auth) PromptIfNeeded(ctx context.Context, f Failure) (Retry, error) {
	a.prompt.Lock()
	defer a.prompt.Unlock()
	origin := f.Origin
	switch {
	case slices.Contains(a.strings("github-domains"), origin):
		return a.promptGitHub(ctx, f)
	case slices.Contains(a.strings("gitlab-domains"), origin):
		return a.promptGitLab(ctx, f)
	case origin == "bitbucket.org" || origin == "api.bitbucket.org":
		return a.promptBitbucket(ctx, f)
	}
	if f.StatusCode == 404 {
		return Retry{StoreAuth: false}, nil
	}
	if !a.interactive() {
		var message string
		switch f.StatusCode {
		case 401:
			message = "The '" + Sanitize(f.URL) + "' URL required authentication (HTTP 401).\nYou must be using the interactive console to authenticate"
		case 403:
			message = "The '" + Sanitize(f.URL) + "' URL could not be accessed (HTTP 403): " + f.Reason
		default:
			message = "Unknown error code '" + strconv.Itoa(f.StatusCode) + "', reason: " + f.Reason
		}
		return Retry{}, &TransportError{Message: message, StatusCode: f.StatusCode}
	}
	if a.Has(origin) {
		if f.RetryCount == 0 {
			return Retry{Retry: true, StoreAuth: false}, nil
		}
		return Retry{}, &TransportError{Message: fmt.Sprintf("Invalid credentials (HTTP %d) for '%s', aborting.", f.StatusCode, Sanitize(f.URL)), StatusCode: f.StatusCode}
	}
	username, err := a.io.Ask(ctx, ui.Question{Lead: "    Authentication required (<info>" + origin + "</info>):", Composer: "      Username: ",
		Title: "Username for <pico-name>" + ui.Escape(origin) + "</pico-name>", Body: "This repository needs a login."}, "")
	if err != nil {
		return Retry{}, err
	}
	pass, err := a.io.AskSecret(ctx, ui.Question{Composer: "      Password: ", Title: "Password for <pico-name>" + ui.Escape(origin) + "</pico-name>"})
	if err != nil {
		return Retry{}, err
	}
	a.set(origin, username, pass)
	storeAuth, _ := a.config.Get("store-auths", 0)
	return Retry{Retry: true, StoreAuth: storeAuth}, nil
}

func (a *Auth) promptGitHub(ctx context.Context, f Failure) (Retry, error) {
	origin := f.Origin
	if a.Has(origin) && f.RetryCount == 0 {
		return Retry{Retry: true, StoreAuth: false}, nil
	}
	message := "\n"
	switch {
	case requiresSSO(f.Headers):
		a.writeError(ui.Normal, "GitHub API token requires SSO authorization. Authorize this token at "+Sanitize(ssoURLFrom(f.Headers))+"\n")
		if !a.interactive() {
			return Retry{}, &TransportError{Message: "Could not authenticate against " + origin, StatusCode: 403}
		}
		if _, err := a.io.Ask(ctx, ui.Question{Composer: "After authorizing your token, confirm that you would like to retry the request",
			Title: "Authorize the token, then press Enter to retry"}, ""); err != nil {
			return Retry{}, err
		}
		return Retry{Retry: true, StoreAuth: false}, nil
	case isRateLimited(f.Headers):
		limit, reset := rateLimit(f.Headers)
		if limit == "?" {
			limit = "0"
		}
		advice := "Create a GitHub OAuth token to go over the API rate limit."
		if a.Has(origin) {
			advice = "Review your configured GitHub OAuth token or enter a new one to go over the API rate limit."
		}
		message = fmt.Sprintf("GitHub API limit (%s calls/hr) is exhausted, could not fetch %s. %s You can also wait until %s for the rate limit to reset.\n", limit, Sanitize(f.URL), advice, reset)
	default:
		if apiMessage, ok := gitHubMessage(f.Body); ok {
			message += "Could not fetch " + Sanitize(f.URL) + ": " + apiMessage
		} else {
			message += "Could not fetch " + Sanitize(f.URL) + ", please "
			if a.Has(origin) {
				message += "review your configured GitHub OAuth token or enter a new one to access private repos"
			} else {
				message += "create a GitHub OAuth token to access private repos"
			}
		}
	}
	if a.githubFromGitConfig(ctx, origin) {
		return Retry{Retry: true, StoreAuth: false}, nil
	}
	if !a.interactive() {
		// The message is otherwise only shown when prompting for a token (ec0337d29).
		return Retry{}, &TransportError{Message: "Could not authenticate against " + origin + ": " + strings.Trim(message, phpjson.TrimSet), StatusCode: 401}
	}
	ok, err := a.githubInteractive(ctx, origin, message)
	if err != nil {
		return Retry{}, err
	}
	if ok {
		return Retry{Retry: true, StoreAuth: false}, nil
	}
	return Retry{}, &TransportError{Message: "Could not authenticate against " + origin, StatusCode: 401}
}

func (a *Auth) githubFromGitConfig(ctx context.Context, origin string) bool {
	if !slices.Contains(a.strings("github-domains"), origin) {
		return false
	}
	token, ok := a.gitConfig(ctx, "github.accesstoken")
	if !ok {
		return false
	}
	a.set(origin, strings.TrimSpace(token), "x-oauth-basic")
	return true
}

func (a *Auth) promptGitLab(ctx context.Context, f Failure) (Retry, error) {
	origin := f.Origin
	reason := "to go over the API rate limit"
	if f.StatusCode == 401 {
		reason = "to access private repos"
	}
	message := "\nCould not fetch " + Sanitize(f.URL) + ", enter your " + origin + " credentials " + reason
	before, had := a.Get(origin)
	if had && (passwordIs(before, "gitlab-ci-token", "private-token", "oauth2") || before.Username == "gitlab-ci-token") {
		return Retry{}, &TransportError{Message: "Invalid credentials for '" + Sanitize(f.URL) + "', aborting.", StatusCode: f.StatusCode}
	}
	if !a.GitLabFromConfig(ctx, origin) {
		ok := false
		if a.interactive() {
			var err error
			if ok, err = a.gitlabInteractive(ctx, Scheme(f.URL), origin, message); err != nil {
				return Retry{}, err
			}
		}
		if !ok {
			return Retry{}, &TransportError{Message: "Could not authenticate against " + origin, StatusCode: 401}
		}
	}
	if after, has := a.Get(origin); had && has && after.Username == before.Username && password(after) == password(before) && (after.Password == nil) == (before.Password == nil) {
		return Retry{}, &TransportError{Message: "Invalid credentials for '" + Sanitize(f.URL) + "', aborting.", StatusCode: f.StatusCode}
	}
	return Retry{Retry: true, StoreAuth: false}, nil
}

// GitLabFromConfig is GitLab::authorizeOAuth: a token from git config or the gitlab-token setting.
func (a *Auth) GitLabFromConfig(ctx context.Context, origin string) bool {
	bcOrigin := portSuffix.ReplaceAllString(origin, "")
	domains := a.strings("gitlab-domains")
	if !slices.Contains(domains, origin) && !slices.Contains(domains, bcOrigin) {
		return false
	}
	if token, ok := a.gitConfig(ctx, "gitlab.accesstoken"); ok {
		a.set(origin, strings.TrimSpace(token), "oauth2")
		return true
	}
	if user, ok := a.gitConfig(ctx, "gitlab.deploytoken.user"); ok {
		if token, ok := a.gitConfig(ctx, "gitlab.deploytoken.token"); ok {
			a.set(origin, strings.TrimSpace(user), strings.TrimSpace(token))
			return true
		}
	}
	v, _ := a.config.Get("gitlab-token", 0)
	tokens, _ := v.(*phpjson.Array)
	if tokens == nil {
		return false
	}
	var token any
	if t, ok := tokens.GetString(origin); ok && t != nil {
		token = t
	}
	if t, ok := tokens.GetString(bcOrigin); ok && t != nil {
		token = t
	}
	if token == nil {
		return false
	}
	username, pass := phpjson.ToString(token), "private-token"
	if arr, ok := token.(*phpjson.Array); ok {
		u, _ := arr.GetString("username")
		t, _ := arr.GetString("token")
		username, pass = phpjson.ToString(u), phpjson.ToString(t)
	}
	if slices.Contains([]string{"private-token", "gitlab-ci-token", "oauth2"}, username) {
		username, pass = pass, username
	}
	a.set(origin, username, pass)
	return true
}

func (a *Auth) promptBitbucket(ctx context.Context, f Failure) (Retry, error) {
	origin := "bitbucket.org"
	askForToken := true
	if creds, ok := a.Get(origin); ok {
		switch {
		case creds.Username != "x-token-auth":
			token, err := a.bitbucketRequestToken(ctx, origin, creds.Username, password(creds))
			if err != nil {
				return Retry{}, err
			}
			if token != "" {
				a.set(origin, "x-token-auth", token)
				askForToken = false
			}
		default:
			a.mu.Lock()
			retried := a.bitbucketRetry[f.URL]
			a.bitbucketRetry[f.URL] = true
			a.mu.Unlock()
			if retried {
				return Retry{}, &TransportError{Message: "Could not authenticate against " + origin, StatusCode: 401}
			}
			askForToken = false
		}
	}
	if askForToken {
		reason := "go over the API rate limit"
		if f.StatusCode == 401 || f.StatusCode == 403 {
			reason = "access private repos"
		}
		message := "\nCould not fetch " + Sanitize(f.URL) + ", please create a bitbucket OAuth token to " + reason
		ok := false
		if token, found := a.gitConfig(ctx, "bitbucket.accesstoken"); found {
			a.set(origin, "x-token-auth", strings.TrimSpace(token))
			ok = true
		} else if a.interactive() {
			var err error
			if ok, err = a.bitbucketInteractive(ctx, origin, message); err != nil {
				return Retry{}, err
			}
		}
		if !ok {
			return Retry{}, &TransportError{Message: "Could not authenticate against " + origin, StatusCode: 401}
		}
	}
	return Retry{Retry: true, StoreAuth: false}, nil
}

// StoreAuth is AuthHelper::storeAuth: it saves the http-basic credentials for origin to auth.json
// when store-auths is true, or after asking when it is "prompt".
func (a *Auth) StoreAuth(ctx context.Context, origin string, storeAuth any) error {
	source := a.config.AuthSource
	if source == nil {
		return nil
	}
	store := storeAuth == true
	if storeAuth == "prompt" && a.io != nil {
		for {
			answer, err := a.io.Choose(ctx, ui.Question{Composer: "Do you want to store credentials for " + origin + " in " + source.Name() + " ? [Yn] ",
				Title: "Save the credentials for <pico-name>" + ui.Escape(origin) + "</pico-name>?", Body: "Pico writes them to " + ui.Escape(source.Name()) + ".",
				Choices: []ui.Choice{{Key: "y", Label: "Yes, save them"}, {Key: "n", Label: "No, use them for this run"}}}, "y")
			if err != nil {
				return err
			}
			answer = strings.ToLower(strings.TrimSpace(answer))
			if answer == "" {
				answer = "y"
			}
			if answer[0] == 'y' || answer[0] == 'n' {
				store = answer[0] == 'y'
				break
			}
			a.notify(ui.Normal, ui.Failure("<error>Please answer (y)es or (n)o</error>", "Answer y or n"))
		}
	}
	if !store {
		return nil
	}
	creds, _ := a.Get(origin)
	value := phpjson.NewObject()
	value.SetString("username", creds.Username)
	if creds.Password != nil {
		value.SetString("password", *creds.Password)
	} else {
		value.SetString("password", nil)
	}
	return source.AddConfigSetting("http-basic."+origin, value)
}

func isRateLimited(headers []string) bool {
	for _, header := range headers {
		if ratelimitRemaining.MatchString(strings.TrimSpace(header)) {
			return true
		}
	}
	return false
}

func requiresSSO(headers []string) bool {
	for _, header := range headers {
		if ssoRequired.MatchString(strings.TrimSpace(header)) {
			return true
		}
	}
	return false
}

func ssoURLFrom(headers []string) string {
	for _, header := range headers {
		header = strings.TrimSpace(header)
		if !strings.Contains(strings.ToLower(header), "x-github-sso: required") {
			continue
		}
		if m := ssoURL.FindStringSubmatch(header); m != nil {
			return m[1]
		}
	}
	return ""
}

// rateLimit is GitHub::getRateLimit: the hourly limit and the reset time, "?" when absent.
func rateLimit(headers []string) (limit, reset string) {
	limit, reset = "?", "?"
	for _, header := range headers {
		header = strings.TrimSpace(header)
		if !strings.Contains(strings.ToLower(header), "x-ratelimit-") {
			continue
		}
		name, value, _ := strings.Cut(header, ":")
		value = strings.TrimSpace(value)
		switch strings.ToLower(name) {
		case "x-ratelimit-limit":
			limit = strconv.FormatInt(phpjson.ToInt(value), 10)
		case "x-ratelimit-reset":
			reset = time.Unix(phpjson.ToInt(value), 0).Format("2006-01-02 15:04:05")
		}
	}
	return limit, reset
}

// gitHubMessage is the string "message" of a JSON error body, as AuthHelper reads it.
func gitHubMessage(body []byte) (string, bool) {
	if body == nil {
		return "", false
	}
	decoded, _ := phpjson.Decode(body, true)
	fields, ok := decoded.(*phpjson.Array)
	if !ok {
		return "", false
	}
	value, _ := fields.GetString("message")
	message, ok := value.(string)
	return message, ok
}
