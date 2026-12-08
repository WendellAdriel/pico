package vcs

import (
	"context"
	"strings"

	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpurl"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// svnMaxAuthTries is Svn::MAX_QTY_AUTH_TRIES.
const svnMaxAuthTries = 5

var svnVersionNumber = lazyregexp.New(`(\d+(?:\.\d+)+)`)

// Svn is Composer's Util\Svn: svn commands against a repository, retried with credentials from
// http-basic, the URL or the user when the server asks for them.
type Svn struct {
	env *Env
	// url is the repository the credentials are for.
	url              string
	cacheCredentials bool
	username         string
	password         string
	// hasAuth is nil until credentials are looked up.
	hasAuth *bool
	tries   int
	errs    string
}

// NewSvn returns an svn runner for the repository at url.
func NewSvn(env *Env, url string) *Svn {
	return &Svn{env: env, url: url, cacheCredentials: true}
}

// svnEnviron is Svn::cleanEnv: no DYLD_LIBRARY_PATH.
func svnEnviron(env *Env) []string { return gitutil.UnsetEnv(env.Environ, "DYLD_LIBRARY_PATH") }

// run runs a command in dir and remembers its error output, as ProcessExecutor does.
func (s *Svn) run(ctx context.Context, dir string, args ...string) (string, bool) {
	out, errs, ok := (&gitutil.Git{Environ: svnEnviron(s.env)}).Run(ctx, dir, args...)
	s.errs = errs
	return out, ok
}

// Execute runs an svn command against url once the configuration allows the URL.
func (s *Svn) Execute(ctx context.Context, command []string, url, cwd, path string, verbose bool) (string, error) {
	if err := s.env.Downloader.ProhibitURL(url, transport.SSLOptions{}); err != nil {
		return "", err
	}
	return s.executeWithAuthRetry(ctx, command, cwd, url, path, verbose)
}

// ExecuteLocal runs an svn command on a working copy, with no remote URL.
func (s *Svn) ExecuteLocal(ctx context.Context, command []string, path, cwd string, verbose bool) (string, error) {
	return s.executeWithAuthRetry(ctx, command, cwd, "", path, verbose)
}

func (s *Svn) executeWithAuthRetry(ctx context.Context, svnCommand []string, cwd, url, path string, verbose bool) (string, error) {
	command, err := s.command(ctx, svnCommand, url, path)
	if err != nil {
		return "", err
	}
	out, ok := s.run(ctx, cwd, command...)
	out = dropRedirects(out)
	if verbose && out != "" {
		s.env.IO.WriteErrorAt(ui.Normal, strings.TrimSuffix(out, "\n"))
	}
	if ok {
		return out, nil
	}
	full := strings.Trim(out+"\n"+s.errs, phpjson.TrimSet)
	lower := strings.ToLower(full)
	if !strings.Contains(lower, "could not authenticate to server:") && !strings.Contains(lower, "authorization failed") &&
		!strings.Contains(lower, "svn: e170001:") && !strings.Contains(lower, "svn: e215004:") {
		return "", &RuntimeError{full}
	}
	has, err := s.auth(ctx)
	if err != nil {
		return "", err
	}
	if !has {
		if err := s.askCredentials(ctx); err != nil {
			return "", err
		}
	}
	if s.tries < svnMaxAuthTries {
		s.tries++
		return s.executeWithAuthRetry(ctx, svnCommand, cwd, url, path, verbose)
	}
	return "", &RuntimeError{"wrong credentials provided (" + full + ")"}
}

// dropRedirects leaves out svn's "Redirecting to URL" notices, which Composer does not keep.
func dropRedirects(out string) string {
	if !strings.Contains(out, "Redirecting to URL ") {
		return out
	}
	lines := strings.SplitAfter(out, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if !strings.HasPrefix(line, "Redirecting to URL ") {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "")
}

// SetCacheCredentials is setCacheCredentials: false passes --no-auth-cache with credentials.
func (s *Svn) SetCacheCredentials(cache bool) { s.cacheCredentials = cache }

// askCredentials is doAuthDance.
func (s *Svn) askCredentials(ctx context.Context) error {
	if !s.env.IO.Interactive() {
		return &RuntimeError{"can not ask for authentication in non interactive mode"}
	}
	server := transport.Sanitize(s.url)
	user, err := s.env.IO.Ask(ctx, ui.Question{Lead: "The Subversion server (" + server + ") requested credentials:", Composer: "Username: ",
		Title: "Subversion username for <pico-name>" + ui.Escape(server) + "</pico-name>", Body: "The repository needs a login."}, "")
	if err != nil {
		return err
	}
	pass, err := s.env.IO.AskSecret(ctx, ui.Question{Composer: "Password: ", Title: "Subversion password for <pico-name>" + ui.Escape(server) + "</pico-name>"})
	if err != nil {
		return err
	}
	cache, err := s.env.IO.Confirm(ctx, ui.Question{Composer: "Should Subversion cache these credentials? (yes/no) ",
		Title: "Let Subversion remember this login?", Body: "Subversion keeps it in its own credential store."}, true)
	if err != nil {
		return err
	}
	has := true
	s.hasAuth, s.username, s.password, s.cacheCredentials = &has, user, pass, cache
	return nil
}

// command is getCommand: the command with --non-interactive, the credentials, -- and the URL.
func (s *Svn) command(ctx context.Context, cmd []string, url, path string) ([]string, error) {
	command := append(append([]string{}, cmd...), "--non-interactive")
	has, err := s.auth(ctx)
	if err != nil {
		return nil, err
	}
	if has {
		if !s.cacheCredentials {
			command = append(command, "--no-auth-cache")
		}
		command = append(command, "--username", s.username, "--password", s.password)
	}
	// Composer passes the empty URL of a local command too, which makes svn log fail with E200007.
	command = append(command, "--")
	if url != "" {
		command = append(command, url)
	}
	if path != "" {
		command = append(command, path)
	}
	return command, nil
}

// auth is hasAuth: credentials from http-basic for the repository's host, else from its URL.
func (s *Svn) auth(context.Context) (bool, error) {
	if s.hasAuth != nil {
		return *s.hasAuth, nil
	}
	has := false
	s.hasAuth = &has
	if s.env.Config.Has("http-basic") {
		basic, err := s.env.Config.Get("http-basic", 0)
		if err != nil {
			return false, err
		}
		if entry, ok := asArray(basic).Value(transport.Host(s.url)).(*phpjson.Array); ok {
			s.username, s.password = phpjson.ToString(entry.Value("username")), phpjson.ToString(entry.Value("password"))
			has = true
			return true, nil
		}
	}
	if u := phpurl.Parse(s.url); u != nil && u.User != nil && phpjson.Truthy(*u.User) {
		s.username = *u.User
		if u.Pass != nil && phpjson.Truthy(*u.Pass) {
			s.password = *u.Pass
		}
		has = true
	}
	return has, nil
}

// BinaryVersion is binaryVersion: the installed svn's version, "" when svn is missing.
func (s *Svn) BinaryVersion(ctx context.Context) string {
	out, _, ok := (&gitutil.Git{Environ: svnEnviron(s.env)}).Run(ctx, "", "svn", "--version")
	if !ok {
		return ""
	}
	if m := svnVersionNumber.FindStringSubmatch(out); m != nil {
		return m[1]
	}
	return ""
}

// MissingToolError is a VCS command that failed because its program is not installed. Its message is
// Composer's; on a color terminal the card names the tool and how to get it.
type MissingToolError struct {
	Tool    string
	Message string
}

func (e *MissingToolError) Error() string { return e.Message }

// toolInstall is where each VCS program comes from.
var toolInstall = map[string]string{
	"svn":    "Install Subversion, which provides svn, and make sure it is on your PATH.",
	"hg":     "Install Mercurial, which provides hg, and make sure it is on your PATH.",
	"fossil": "Install Fossil from fossil-scm.org or your package manager, and make sure it is on your PATH.",
	"p4":     "Install the Helix command-line client p4 from perforce.com, and make sure it is on your PATH.",
}

// Card names the missing program.
func (e *MissingToolError) Card() ui.Card {
	return ui.Card{Tone: ui.ToneError, Title: e.Tool + " is not installed",
		Body: []string{"Pico runs " + e.Tool + " to read and install packages from this repository.", ui.Escape(toolInstall[e.Tool])}}
}
