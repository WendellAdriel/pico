// Package vcs reads package versions from version control repositories: the VcsRepository drivers and
// the Git util they share.
package vcs

import (
	"context"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/WendellAdriel/pico/internal/cache"
	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpurl"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Env is what drivers work with: the IO, config, HTTP downloader with its credentials, and the
// environment VCS commands start from.
type Env struct {
	IO         transport.IO
	Config     *composerconfig.Config
	Downloader *transport.Downloader
	Environ    []string
}

func (e *Env) auth() *transport.Auth { return e.Downloader.Auth() }

// repoCache is a driver's cache of repository data, at path under cache-repo-dir.
func (e *Env) repoCache(path string) (*cache.Cache, error) {
	repoDir, err := e.Config.Get("cache-repo-dir", 0)
	if err != nil {
		return nil, err
	}
	readOnly, _ := e.Config.Get("cache-read-only", 0)
	return cache.New(e.IO, phpjson.ToString(repoDir)+"/"+path, cache.DefaultAllowlist, phpjson.Truthy(readOnly)), nil
}

func (e *Env) strings(key string) []string {
	v, _ := e.Config.Get(key, 0)
	list, _ := v.(*phpjson.Array)
	var out []string
	if list != nil {
		for _, value := range list.Values() {
			out = append(out, phpjson.ToString(value))
		}
	}
	return out
}

func (e *Env) getenv(name string) string {
	v, _ := gitutil.LookupEnv(e.Environ, name)
	return v
}

// RuntimeError is RuntimeException: a VCS operation that failed.
type RuntimeError struct{ Message string }

func (e *RuntimeError) Error() string { return e.Message }

// Git is Composer's Util\Git: git commands against a remote, retried with the credentials hosted
// services need.
type Git struct {
	env  *Env
	git  *gitutil.Git
	errs string
}

// NewGit runs git in the environment GitUtil::cleanEnv prepares.
func NewGit(ctx context.Context, env *Env) *Git {
	return &Git{env: env, git: gitutil.New(ctx, env.Environ)}
}

// execute runs a command and remembers its error output, as ProcessExecutor does.
func (g *Git) execute(ctx context.Context, dir string, args ...string) (string, bool) {
	out, errOut, ok := g.git.Run(ctx, dir, args...)
	g.errs = errOut
	return out, ok
}

// ErrorOutput is the error output of the last command.
func (g *Git) ErrorOutput() string { return g.errs }

var (
	sshHostColon   = lazyregexp.New(`^ssh://[^@/]+@(?:\[[^\]]*\]|[^\[:/]+):`)
	portThenPath   = lazyregexp.New(`^[0-9]+(?:/|\n?$)`) // PCRE's $ also matches before a final newline.
	remoteAuth     = lazyregexp.New(`(?im)^(?:composer|origin)\s+https?://(.+):(.+)@([^/]+)`)
	authFailureURL = lazyregexp.New(`(?i)^(https?://)([^/]+)(.*)$`)
	headBranch     = lazyregexp.New(`^\s*HEAD branch:\s(.+?)\s*$`)
)

var authFailures = []string{
	"fatal: Authentication failed",
	"remote error: Invalid username or password.",
	"error: 401 Unauthorized",
	"fatal: unable to access",
	"fatal: could not read Username",
}

// CheckOwnership is checkForRepoOwnershipError: git's refusal to use a repository someone else owns.
func CheckOwnership(output, path string) error {
	if strings.Contains(output, "fatal: detected dubious ownership") {
		return &RuntimeError{`The repository at "` + path + `" does not have the correct ownership and git refuses to use it:` + "\n\n" + output}
	}
	return nil
}

// domainsPattern is getGitHubDomainsRegex and getGitLabDomainsRegex: the configured domains, quoted.
func (g *Git) domainsPattern(key string) string {
	domains := g.env.strings(key)
	for i, d := range domains {
		domains[i] = regexp.QuoteMeta(d)
	}
	return "(" + strings.Join(domains, "|") + ")"
}

// RunCommands is runCommands: each command with %url% and %sanitizedUrl% replaced, retried with
// credentials for GitHub, GitLab, Bitbucket and other hosts that refuse anonymous access. The
// first command of an initial clone runs in the current directory.
func (g *Git) RunCommands(ctx context.Context, commands [][]string, rawURL, cwd string, initialClone bool) (string, error) {
	if err := g.env.Downloader.ProhibitURL(rawURL, transport.SSLOptions{}); err != nil {
		return "", err
	}
	if sshMissingPort(rawURL) {
		return "", &ArgumentError{"The source URL " + transport.Sanitize(rawURL) + ` is invalid, ssh URLs should have a port number after ":".` + "\n" +
			"Use ssh://git@example.com:22/path or just git@example.com:path if you do not want to provide a password or custom port."}
	}
	r := &commandRun{g: g, ctx: ctx, commands: commands, cwd: cwd, initialClone: initialClone, auth: g.env.auth()}
	if !initialClone {
		remotes, _ := g.execute(ctx, cwd, "git", "remote", "-v")
		if m := remoteAuth.FindStringSubmatch(remotes); m != nil && !r.auth.Has(m[3]) {
			user, pass := phpurl.RawURLDecode(m[1]), phpurl.RawURLDecode(m[2])
			r.auth.Set(m[3], user, &pass)
		}
	}
	github := g.domainsPattern("github-domains")
	protocols := g.env.strings("github-protocols")
	if done, err := r.githubProtocols(rawURL, github, protocols); done || err != nil {
		return r.result(err)
	}

	githubSSH := compiled(`(?i)^git@` + github + `:(.+?)\.git$`)
	bypassSSH := matchFold(githubSSH, rawURL) && !slices.Contains(protocols, "ssh")
	if !bypassSSH && r.try(rawURL) {
		return r.output, nil
	}
	r.errorMsg = g.errs
	gitlab := g.domainsPattern("gitlab-domains")
	githubMatch := submatchFold(githubSSH, rawURL)
	if githubMatch == nil {
		githubMatch = submatchFold(compiled(`(?i)^https?://`+github+`/(.*?)(?:\.git)?$`), rawURL)
	}
	bitbucketMatch := firstMatch(rawURL,
		`(?i)^(https?)://(bitbucket\.org)/(.*?)(?:\.git)?$`,
		`(?i)^(git)@(?:ssh\.)?(bitbucket\.org):(.+?\.git)$`,
		`(?i)^(ssh)://git@(?:ssh\.)?(bitbucket\.org)/(.*?)(?:\.git)?$`)
	gitlabMatch := firstMatch(rawURL, `(?i)^(git)@`+gitlab+`:(.+?\.git)$`, `(?i)^(https?)://`+gitlab+`/(.*)`)
	var done bool
	var err error
	switch {
	case githubMatch != nil:
		done, err = r.withGitHub(githubMatch)
	case bitbucketMatch != nil:
		done, err = r.withBitbucket(rawURL, bitbucketMatch)
	case gitlabMatch != nil:
		done, err = r.withGitLab(gitlabMatch)
	default:
		done, err = r.withHostCredentials(rawURL)
	}
	if done || err != nil {
		return r.result(err)
	}
	if initialClone {
		_ = os.RemoveAll(cwd)
	}
	command := strings.Join(r.lastCommand, " ")
	errorMsg := r.errorMsg
	if len(r.credentials) > 0 {
		command = maskCredentials(command, r.credentials)
		errorMsg = maskCredentials(errorMsg, r.credentials)
	}
	return "", g.fail(ctx, "Failed to execute "+command+"\n\n"+errorMsg, rawURL)
}

// commandRun is one RunCommands call: the commands, the output and last command of the latest attempt,
// and the credentials and error message the final failure reports.
type commandRun struct {
	g            *Git
	ctx          context.Context
	commands     [][]string
	cwd          string
	initialClone bool
	auth         *transport.Auth
	output       string
	lastCommand  []string
	credentials  []string
	errorMsg     string
}

// result is what RunCommands returns once an attempt succeeded (err nil) or failed for good.
func (r *commandRun) result(err error) (string, error) {
	if err != nil {
		return "", err
	}
	return r.output, nil
}

// try runs every command against u and reports whether all of them succeeded.
func (r *commandRun) try(u string) bool {
	var outputs []string
	ok := true
	for i, cmd := range r.commands {
		r.lastCommand = make([]string, len(cmd))
		for j, arg := range cmd {
			switch arg {
			case "%url%":
				arg = u
			case "%sanitizedUrl%":
				arg = transport.StripCredentials(u)
			}
			r.lastCommand[j] = arg
		}
		dir := r.cwd
		if r.initialClone && i == 0 {
			dir = ""
		}
		out, success := r.g.execute(r.ctx, dir, r.lastCommand...)
		outputs = append(outputs, out)
		if !success {
			ok = false
			break
		}
	}
	r.output = strings.Join(outputs, "")
	return ok
}

// authURL is scheme followed by user and pass, URL-encoded, then rest.
func authURL(scheme, user, pass, rest string) string {
	return scheme + phpurl.RawURLEncode(user) + ":" + phpurl.RawURLEncode(pass) + "@" + rest
}

// tryWith runs the commands against a URL carrying user and pass, and remembers the credentials to mask
// when it fails.
func (r *commandRun) tryWith(scheme, user, pass, rest string, creds transport.Credentials) bool {
	if r.try(authURL(scheme, user, pass, rest)) {
		return true
	}
	r.credentials = []string{phpurl.RawURLEncode(creds.Username), phpurl.RawURLEncode(password(creds))}
	return false
}

// githubProtocols tries a GitHub URL over each configured protocol. Without credentials and a terminal to
// ask for them, failing them all is final.
func (r *commandRun) githubProtocols(rawURL, github string, protocols []string) (bool, error) {
	m := compiled(`^(?:https?|git)://` + github + `/(.*)`).FindStringSubmatch(rawURL)
	if m == nil {
		return false, nil
	}
	var messages []string
	for _, protocol := range protocols {
		protoURL := protocol + "://" + m[1] + "/" + m[2]
		if protocol == "ssh" {
			protoURL = "git@" + m[1] + ":" + m[2]
		}
		if r.try(protoURL) {
			return true, nil
		}
		messages = append(messages, "- "+protoURL+"\n"+indentLines(r.g.errs))
		if r.initialClone {
			_ = os.RemoveAll(r.cwd)
		}
	}
	if !r.auth.Has(m[1]) && !r.g.env.IO.Interactive() {
		return false, r.g.fail(r.ctx, "Failed to clone "+rawURL+" via "+strings.Join(protocols, ", ")+" protocols, aborting.\n\n"+strings.Join(messages, "\n"), rawURL)
	}
	return false, nil
}

func (r *commandRun) withGitHub(m []string) (bool, error) {
	origin := m[1]
	if !r.auth.Has(origin) && !r.auth.GitHubOAuth(r.ctx, origin) && r.g.env.IO.Interactive() {
		if _, err := r.auth.GitHubInteractive(r.ctx, origin, "Cloning failed using an ssh key for authentication, enter your GitHub credentials to access private repos"); err != nil {
			return false, err
		}
	}
	if creds, ok := r.auth.Get(origin); ok {
		if r.tryWith("https://", creds.Username, password(creds), origin+"/"+m[2]+".git", creds) {
			return true, nil
		}
		r.errorMsg = r.g.errs
	}
	return false, nil
}

func (r *commandRun) withBitbucket(rawURL string, m []string) (bool, error) {
	domain, repo := m[2], m[3]
	if !strings.HasSuffix(repo, ".git") {
		repo += ".git"
	}
	if !r.auth.Has(domain) && !r.auth.BitbucketOAuth(r.ctx, domain) && r.g.env.IO.Interactive() {
		if _, err := r.auth.BitbucketInteractive(r.ctx, domain, "Enter your Bitbucket credentials to access private repos"); err != nil {
			return false, err
		}
		token := r.auth.BitbucketToken()
		r.auth.Set(domain, "x-token-auth", &token)
	}
	if creds, ok := r.auth.Get(domain); ok {
		user := creds.Username
		if strings.HasPrefix(password(creds), "ATAT") {
			user = "x-bitbucket-api-token-auth"
		}
		// Composer's first Bitbucket attempt records no credentials to mask, so it uses try.
		if r.try(authURL("https://", user, password(creds), domain+"/"+repo)) {
			return true, nil
		}
		if user != "x-token-auth" {
			token, err := r.auth.BitbucketRequestToken(r.ctx, domain, user, password(creds))
			if err != nil {
				return false, err
			}
			if token != "" {
				r.auth.Set(domain, "x-token-auth", &token)
			}
		}
	}
	if creds, ok := r.auth.Get(domain); ok {
		if r.tryWith("https://", creds.Username, password(creds), domain+"/"+repo, creds) {
			return true, nil
		}
	}
	if sshURL := "git@ssh.bitbucket.org:" + repo; sshURL != rawURL {
		r.g.env.IO.WriteErrorAt(ui.Normal, "    No bitbucket authentication configured. Falling back to ssh.")
		if r.try(sshURL) {
			return true, nil
		}
		r.errorMsg = r.g.errs
	}
	return false, nil
}

func (r *commandRun) withGitLab(m []string) (bool, error) {
	scheme, origin := m[1], m[2]
	if scheme == "git" {
		scheme = "https"
	}
	if !r.auth.Has(origin) && !r.auth.GitLabFromConfig(r.ctx, origin) && r.g.env.IO.Interactive() {
		if _, err := r.auth.GitLabInteractive(r.ctx, scheme, origin, "Cloning failed, enter your GitLab credentials to access private repos"); err != nil {
			return false, err
		}
	}
	if creds, ok := r.auth.Get(origin); ok {
		user, pass := creds.Username, password(creds)
		if pass == "private-token" || pass == "oauth2" || pass == "gitlab-ci-token" { // #nosec G101 -- GitLab token markers, not secrets.
			user, pass = pass, user
		}
		if r.tryWith(scheme+"://", user, pass, origin+"/"+m[3], creds) {
			return true, nil
		}
		r.errorMsg = r.g.errs
	}
	return false, nil
}

// withHostCredentials retries any other host that refused the clone with the credentials Composer has for
// it, or asks for them on a terminal and stores them once they work.
func (r *commandRun) withHostCredentials(rawURL string) (bool, error) {
	m := r.g.authenticationFailure(rawURL)
	if m == nil {
		return false, nil
	}
	host, authParts, hasParts := m[2], "", false
	if before, after, found := strings.Cut(host, "@"); found {
		authParts, host, hasParts = before, after, true
	}
	var creds *transport.Credentials
	var storeAuth any = false
	if c, ok := r.auth.Get(host); ok {
		creds = &c
	} else if r.g.env.IO.Interactive() {
		defaultUsername := ""
		if hasParts && authParts != "" {
			defaultUsername, _, _ = strings.Cut(authParts, ":")
		}
		ui.Report(r.g.env.IO, ui.Verbose, ui.Warning("<warning>"+strings.TrimSpace(r.errorMsg)+"</warning>", "Git asked for credentials", ui.Escape(strings.TrimSpace(r.errorMsg))))
		user, err := r.g.env.IO.Ask(r.ctx, ui.Question{Lead: "    Authentication required (<info>" + host + "</info>):", Composer: "      Username: ",
			Title: "Git username for <pico-name>" + ui.Escape(host) + "</pico-name>", Body: "The repository needs a login."}, defaultUsername)
		if err != nil {
			return false, err
		}
		pass, err := r.g.env.IO.AskSecret(r.ctx, ui.Question{Composer: "      Password: ", Title: "Git password for <pico-name>" + ui.Escape(host) + "</pico-name>"})
		if err != nil {
			return false, err
		}
		creds = &transport.Credentials{Username: user, Password: &pass}
		storeAuth, _ = r.g.env.Config.Get("store-auths", 0)
	}
	if creds == nil {
		return false, nil
	}
	if r.tryWith(m[1], creds.Username, password(*creds), host+m[3], *creds) {
		r.auth.Set(host, creds.Username, creds.Password)
		if err := r.auth.StoreAuth(r.ctx, host, storeAuth); err != nil {
			return false, err
		}
		return true, nil
	}
	r.errorMsg = r.g.errs
	return false, nil
}

// compiledPatterns holds the patterns RunCommands builds from the configured domains, compiled once each.
var compiledPatterns sync.Map

func compiled(pattern string) *regexp.Regexp {
	if re, ok := compiledPatterns.Load(pattern); ok {
		return re.(*regexp.Regexp)
	}
	re, _ := compiledPatterns.LoadOrStore(pattern, regexp.MustCompile(pattern))
	return re.(*regexp.Regexp)
}

func password(c transport.Credentials) string {
	if c.Password == nil {
		return ""
	}
	return *c.Password
}

func firstMatch(s string, patterns ...string) []string {
	for _, pattern := range patterns {
		if m := submatchFold(compiled(pattern), s); m != nil {
			return m
		}
	}
	return nil
}

func (g *Git) authenticationFailure(rawURL string) []string {
	m := submatchFold(authFailureURL, rawURL)
	if m == nil {
		return nil
	}
	for _, failure := range authFailures {
		if strings.Contains(g.errs, failure) {
			return m
		}
	}
	return nil
}

// fail is throwException: a missing git gets its own message.
func (g *Git) fail(ctx context.Context, message, rawURL string) error {
	if _, ok := g.execute(ctx, "", "git", "--version"); !ok {
		return &RuntimeError{transport.Sanitize("Failed to clone " + rawURL + ", git was not found, check that it is installed and in your PATH env.\n\n" + g.errs)}
	}
	return &RuntimeError{transport.Sanitize(message)}
}

// nonSecretCredentials is Url::NON_SECRET_CREDENTIALS: usernames that mark a token and stay readable.
var nonSecretCredentials = []string{"private-token", "x-token-auth", "oauth2", "gitlab-ci-token", "x-oauth-basic"}

// maskCredentials shortens each credential to its first and last three characters.
func maskCredentials(text string, credentials []string) string {
	var pairs []string
	for _, credential := range credentials {
		masked := "XXX"
		switch {
		case slices.Contains(nonSecretCredentials, credential):
			masked = credential
		case len(credential) > 6:
			masked = credential[:3] + "..." + credential[len(credential)-3:]
		case len(credential) > 3:
			masked = credential[:3] + "..."
		}
		pairs = append(pairs, credential, masked)
	}
	// str_replace with arrays replaces each credential in turn over the whole text.
	for i := 0; i < len(pairs); i += 2 {
		if pairs[i] != "" {
			text = strings.ReplaceAll(text, pairs[i], pairs[i+1])
		}
	}
	return text
}

// SyncMirror is syncMirror: it updates the bare mirror at dir, or clones it. False means the update
// failed but an older mirror remains.
func (g *Git) SyncMirror(ctx context.Context, rawURL, dir string) (bool, error) {
	if network := g.env.getenv("COMPOSER_DISABLE_NETWORK"); phpjson.Truthy(network) && network != "prime" {
		ui.Report(g.env.IO, ui.Normal, ui.Warning("<warning>Aborting git mirror sync of "+transport.Sanitize(rawURL)+" as network is disabled</warning>",
			"Git mirror not synced", ui.Escape(transport.Sanitize(rawURL)+" keeps its cached copy because COMPOSER_DISABLE_NETWORK is set.")))
		return false, nil
	}
	if fsutil.IsDir(dir) {
		if out, ok := g.execute(ctx, dir, "git", "rev-parse", "--git-dir"); ok && strings.TrimSpace(out) == "." {
			_, err := g.RunCommands(ctx, [][]string{
				{"git", "remote", "set-url", "origin", "--", "%url%"},
				{"git", "-c", "remote.origin.followRemoteHEAD=always", "remote", "update", "--prune", "origin"},
				{"git", "gc", "--auto"},
			}, rawURL, dir, false)
			_, resetErr := g.RunCommands(ctx, [][]string{{"git", "remote", "set-url", "origin", "--", "%sanitizedUrl%"}}, rawURL, dir, false)
			if err == nil {
				err = resetErr
			}
			if err != nil {
				ui.Report(g.env.IO, ui.Debug, ui.Failure("<error>Sync mirror failed: "+err.Error()+"</error>", "Git mirror sync failed", ui.Escape(err.Error())))
				return false, nil //nolint:nilerr // a failed update keeps the older mirror, as Composer does.
			}
			return true, nil
		}
	}
	if err := CheckOwnership(g.errs, dir); err != nil {
		return false, err
	}
	_ = os.RemoveAll(dir)
	if _, err := g.RunCommands(ctx, [][]string{{"git", "clone", "--mirror", "--", "%url%", dir}}, rawURL, dir, true); err != nil {
		return false, err
	}
	if _, err := g.RunCommands(ctx, [][]string{{"git", "remote", "set-url", "origin", "--", "%sanitizedUrl%"}}, rawURL, dir, false); err != nil {
		return false, err
	}
	return true, nil
}

// FetchRefOrSyncMirror is fetchRefOrSyncMirror: it syncs the mirror unless it already has ref, and
// reports whether the mirror ends up with it.
func (g *Git) FetchRefOrSyncMirror(ctx context.Context, rawURL, dir, ref, prettyVersion string) (bool, error) {
	in, err := g.refInMirror(ctx, dir, ref)
	if err != nil {
		return false, err
	}
	if !in {
		if ok, err := g.SyncMirror(ctx, rawURL, dir); !ok || err != nil {
			return false, err
		}
		return g.refInMirror(ctx, dir, ref)
	}
	if !fullHash.MatchString(ref) || prettyVersion == "" {
		return true, nil
	}
	// A tag created after the commit was cached is missing from the mirror, so sync to fetch it.
	branch := regexp.QuoteMeta(devAffixes.ReplaceAllString(prettyVersion, ""))
	branches, haveBranches := g.execute(ctx, dir, "git", "branch")
	tags, haveTags := g.execute(ctx, dir, "git", "tag")
	if haveBranches && !regexp.MustCompile(`(?m)^[\s*]*v?`+branch+`$`).MatchString(branches) &&
		haveTags && !regexp.MustCompile(`(?m)^[\s*]*`+branch+`$`).MatchString(tags) {
		if _, err := g.SyncMirror(ctx, rawURL, dir); err != nil {
			return false, err
		}
	}
	return true, nil
}

// refInMirror is checkRefIsInMirror.
func (g *Git) refInMirror(ctx context.Context, dir, ref string) (bool, error) {
	if fsutil.IsDir(dir) {
		if out, ok := g.execute(ctx, dir, "git", "rev-parse", "--git-dir"); ok && strings.TrimSpace(out) == "." {
			if _, ok := g.execute(ctx, dir, "git", "rev-parse", "--quiet", "--verify", ref+"^{commit}"); ok {
				return true, nil
			}
		}
	}
	return false, CheckOwnership(g.errs, dir)
}

// FetchUpdatesMirrorHead reports whether git 2.48+ keeps a mirror's HEAD on the remote default branch.
func (g *Git) FetchUpdatesMirrorHead() bool { return g.git.AtLeast("2.48.0") }

// MirrorDefaultBranch is getMirrorDefaultBranch: the remote's HEAD branch, or "" when unknown.
func (g *Git) MirrorDefaultBranch(ctx context.Context, rawURL, dir string, local bool) string {
	if phpjson.Truthy(g.env.getenv("COMPOSER_DISABLE_NETWORK")) {
		return ""
	}
	var output string
	if local {
		output, _ = g.execute(ctx, dir, "git", "remote", "show", "origin")
	} else {
		var err error
		output, err = g.RunCommands(ctx, [][]string{{"git", "remote", "set-url", "origin", "--", "%url%"}, {"git", "remote", "show", "origin"}}, rawURL, dir, false)
		if _, resetErr := g.RunCommands(ctx, [][]string{{"git", "remote", "set-url", "origin", "--", "%sanitizedUrl%"}}, rawURL, dir, false); err == nil {
			err = resetErr
		}
		if err != nil {
			ui.Report(g.env.IO, ui.Debug, ui.Failure("<error>Failed to fetch root identifier from remote: "+err.Error()+"</error>", "Can't read the default branch", ui.Escape(err.Error())))
			return ""
		}
	}
	for _, line := range gitutil.SplitLines(output) {
		if m := headBranch.FindStringSubmatch(line); m != nil {
			return m[1]
		}
	}
	return ""
}

// indentLines is preg_replace('#^#m', '  ', ...): two spaces before each line, but not after a final
// newline.
func indentLines(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if i < len(lines)-1 || line != "" || i == 0 {
			lines[i] = "  " + line
		}
	}
	return strings.Join(lines, "\n")
}

// ArgumentError is InvalidArgumentException.
type ArgumentError struct{ Message string }

func (e *ArgumentError) Error() string { return e.Message }

// sshMissingPort reports an ssh URL with something other than a port after the host's colon, as
// git takes ssh://git@host:path for host:path. The host may be an IPv6 address in brackets (2b8be61e5).
func sshMissingPort(url string) bool {
	m := sshHostColon.FindString(url)
	if m == "" {
		return false
	}
	rest := url[len(m):]
	return rest != "" && rest != "\n" && !portThenPath.MatchString(rest)
}
