package vcs

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/cache"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// GitLabDriver reads a GitLab project through the v4 API, or through a git clone when the API
// refuses and nobody can enter credentials.
type GitLabDriver struct {
	base
	scheme               string
	namespace            string
	repository           string
	project              any
	projectFetched       bool
	commits              map[string]*phpjson.Array
	tags                 *Refs
	branches             *Refs
	gitDriver            *GitDriver
	protocol             string
	isPrivate            bool
	hasNonstandardOrigin bool
}

var (
	gitlabURL   = lazyregexp.New(`^(?:(?P<scheme>https?)://(?P<domain>.+?)(?::(?P<port>[0-9]+))?/|git@(?P<domain2>[^:]+):)(?P<parts>.+)/(?P<repo>[^/]+?)(?:\.git|/)?\n?$`)
	anySHA      = lazyregexp.New(`[a-fA-F0-9]{40}`)
	portNumbers = lazyregexp.New(`:\d+`)
)

// gitlabMatch holds URL_REGEX's groups; port is nil when the URL has none.
type gitlabMatch struct {
	scheme, domain, parts, repo string
	port                        *string
}

func matchGitLabURL(rawURL string) *gitlabMatch {
	m := gitlabURL.FindStringSubmatchIndex(rawURL)
	if m == nil {
		return nil
	}
	group := func(name string) (string, bool) {
		i := gitlabURL.SubexpIndex(name)
		if m[2*i] < 0 {
			return "", false
		}
		return rawURL[m[2*i]:m[2*i+1]], true
	}
	out := &gitlabMatch{}
	out.scheme, _ = group("scheme")
	if domain, ok := group("domain"); ok {
		out.domain = domain
	} else {
		out.domain, _ = group("domain2")
	}
	out.parts, _ = group("parts")
	out.repo, _ = group("repo")
	if port, ok := group("port"); ok {
		out.port = &port
	}
	return out
}

// determineGitLabOrigin finds the configured GitLab domain the URL belongs to, which may include a
// path prefix, and returns it with the URL path parts that remain after it.
func determineGitLabOrigin(domains []string, guessed string, parts []string, port *string) (string, []string, bool) {
	guessed = strings.ToLower(guessed)
	if slices.Contains(domains, guessed) || port != nil && slices.Contains(domains, guessed+":"+*port) {
		if port != nil {
			return guessed + ":" + *port, parts, true
		}
		return guessed, parts, true
	}
	if port != nil {
		guessed += ":" + *port
	}
	for len(parts) > 0 {
		guessed += "/" + parts[0]
		parts = parts[1:]
		if slices.Contains(domains, guessed) || port != nil && slices.Contains(domains, portNumbers.ReplaceAllString(guessed, "")) {
			return guessed, parts, true
		}
	}
	return "", nil, false
}

// NewGitLabDriver configures a GitLab driver for repoConfig's url.
func NewGitLabDriver(_ context.Context, env *Env, repoConfig *phpjson.Array) *GitLabDriver {
	d := &GitLabDriver{base: newBase(env, repoConfig), commits: map[string]*phpjson.Array{}, isPrivate: true}
	d.self = d
	return d
}

// Initialize finds the GitLab instance and project path in the URL and fetches the project.
func (d *GitLabDriver) Initialize(ctx context.Context) error {
	m := matchGitLabURL(d.url)
	if m == nil {
		return &ArgumentError{"The GitLab repository URL " + transport.Sanitize(d.url) + " is invalid. It must be the HTTP URL of a GitLab project."}
	}
	switch {
	case m.scheme != "":
		d.scheme = m.scheme
	case d.repoConfig.Value("secure-http") == false:
		d.scheme = "http"
	default:
		d.scheme = "https"
	}
	origin, parts, ok := determineGitLabOrigin(d.env.strings("gitlab-domains"), m.domain, strings.Split(m.parts, "/"), m.port)
	if !ok {
		return &LogicError{"It should not be possible to create a gitlab driver with an unparsable origin URL (" + transport.Sanitize(d.url) + ")"}
	}
	d.originURL = origin
	if protocol, _ := d.env.Config.Get("gitlab-protocol", 0); protocol != nil {
		if p, isString := protocol.(string); isString {
			if p != "git" && p != "http" && p != "https" {
				return &RuntimeError{"gitlab-protocol must be one of git, http."}
			}
			d.protocol = "http"
			if p == "git" {
				d.protocol = "ssh"
			}
		}
	}
	d.hasNonstandardOrigin = strings.ContainsAny(d.originURL, ":/")
	d.namespace = strings.Join(parts, "/")
	d.repository = strings.TrimSuffix(m.repo, ".git")
	repoDir, err := d.env.Config.Get("cache-repo-dir", 0)
	if err != nil {
		return err
	}
	readOnly, _ := d.env.Config.Get("cache-read-only", 0)
	d.cache = cache.New(d.env.IO, phpjson.ToString(repoDir)+"/"+d.originURL+"/"+d.namespace+"/"+d.repository, cache.DefaultAllowlist, phpjson.Truthy(readOnly))
	return d.fetchProject(ctx)
}

// LogicError is LogicException: a state the code should never reach.
type LogicError struct{ Message string }

func (e *LogicError) Error() string { return e.Message }

func (d *GitLabDriver) projectValue(key string) any {
	project, _ := d.project.(*phpjson.Array)
	return project.Value(key)
}

func (d *GitLabDriver) projectIsset(key string) bool {
	project, _ := d.project.(*phpjson.Array)
	return project.Isset(key)
}

// ComposerInformation is the composer.json at identifier with the support and abandoned data
// GitLab knows about filled in.
func (d *GitLabDriver) ComposerInformation(ctx context.Context, identifier string) (*phpjson.Array, error) {
	if d.gitDriver != nil {
		return d.gitDriver.ComposerInformation(ctx, identifier)
	}
	if info := d.infoCache[identifier]; info != nil {
		return info, nil
	}
	composer, err := d.cachedComposerInformation(ctx, identifier)
	if err != nil || composer == nil {
		return composer, err
	}
	support, _ := composer.GetString("support")
	supportArray, isArray := support.(*phpjson.Array)
	if support != nil && !isArray {
		supportArray = phpjson.NewArray()
		composer.SetString("support", supportArray)
	}
	setSupport := func(key, value string) {
		if supportArray == nil {
			supportArray = phpjson.NewArray()
			composer.SetString("support", supportArray)
		}
		supportArray.SetString(key, value)
	}
	webURL := phpjson.ToString(d.projectValue("web_url"))
	if !supportArray.Isset("source") && d.projectIsset("web_url") {
		label, err := d.label(ctx, identifier)
		if err != nil {
			return nil, err
		}
		setSupport("source", webURL+"/-/tree/"+label)
	}
	if !supportArray.Isset("issues") && phpjson.Truthy(d.projectValue("issues_enabled")) && d.projectIsset("web_url") {
		setSupport("issues", webURL+"/-/issues")
	}
	if !composer.Isset("abandoned") && phpjson.Truthy(d.projectValue("archived")) {
		composer.SetString("abandoned", true)
	}
	d.infoCache[identifier] = composer
	return composer, nil
}

// label is the tag, else the branch, pointing at identifier, else identifier itself.
func (d *GitLabDriver) label(ctx context.Context, identifier string) (string, error) {
	for _, list := range []func(context.Context) (*Refs, error){d.Tags, d.Branches} {
		refs, err := list(ctx)
		if err != nil {
			return "", err
		}
		for _, name := range refs.Names() {
			if id, _ := refs.Get(name); id == identifier {
				if phpjson.Truthy(name) {
					return name, nil
				}
				break
			}
		}
	}
	return identifier, nil
}

// FileContent reads file at identifier through the raw files API; a missing file is nil.
func (d *GitLabDriver) FileContent(ctx context.Context, file, identifier string) (*string, error) {
	if d.gitDriver != nil {
		return d.gitDriver.FileContent(ctx, file, identifier)
	}
	if !anySHA.MatchString(identifier) {
		branches, err := d.Branches(ctx)
		if err != nil {
			return nil, err
		}
		if id, ok := branches.Get(identifier); ok {
			identifier = id
		}
	}
	resp, err := d.contents(ctx, d.apiURL()+"/repository/files/"+urlEncodeAll(file)+"/raw?ref="+identifier, false)
	if err != nil {
		if transport.StatusCode(err) == 404 && isTransportError(err) {
			return nil, nil
		}
		return nil, err
	}
	content := string(resp.Body)
	return &content, nil
}

func isTransportError(err error) bool {
	transportErr := (*transport.TransportError)(nil)
	return errors.As(err, &transportErr)
}

// ChangeDate is the commit date the ref listings gave for identifier, if they listed it.
func (d *GitLabDriver) ChangeDate(ctx context.Context, identifier string) (*time.Time, error) {
	if d.gitDriver != nil {
		return d.gitDriver.ChangeDate(ctx, identifier)
	}
	commit, ok := d.commits[identifier]
	if !ok {
		return nil, nil
	}
	raw := phpjson.ToString(commit.Value("committed_date"))
	date, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, &RuntimeError{"DateTimeImmutable::__construct(): Failed to parse time string (" + raw + ")"}
	}
	return &date, nil
}

func (d *GitLabDriver) repositoryURL() string {
	if d.protocol != "" {
		return phpjson.ToString(d.projectValue(d.protocol + "_url_to_repo"))
	}
	if d.isPrivate {
		return phpjson.ToString(d.projectValue("ssh_url_to_repo"))
	}
	return phpjson.ToString(d.projectValue("http_url_to_repo"))
}

// URL is the project's web URL.
func (d *GitLabDriver) URL() string {
	if d.gitDriver != nil {
		return d.gitDriver.URL()
	}
	return phpjson.ToString(d.projectValue("web_url"))
}

// Dist is the API's zip archive of identifier, even when the git fallback reads the repository.
func (d *GitLabDriver) Dist(_ context.Context, identifier string) (*phpjson.Array, error) {
	dist := phpjson.NewArray()
	dist.SetString("type", "zip")
	dist.SetString("url", d.apiURL()+"/repository/archive.zip?sha="+identifier)
	dist.SetString("reference", identifier)
	dist.SetString("shasum", "")
	return dist, nil
}

// Source is the git source at identifier.
func (d *GitLabDriver) Source(identifier string) *phpjson.Array {
	if d.gitDriver != nil {
		return d.gitDriver.Source(identifier)
	}
	source := phpjson.NewArray()
	source.SetString("type", "git")
	source.SetString("url", d.repositoryURL())
	source.SetString("reference", identifier)
	return source
}

// RootIdentifier is the project's default branch.
func (d *GitLabDriver) RootIdentifier(ctx context.Context) (string, error) {
	if d.gitDriver != nil {
		return d.gitDriver.RootIdentifier(ctx)
	}
	return phpjson.ToString(d.projectValue("default_branch")), nil
}

// Branches lists the branches through the paginated API.
func (d *GitLabDriver) Branches(ctx context.Context) (*Refs, error) {
	if d.gitDriver != nil {
		return d.gitDriver.Branches(ctx)
	}
	if d.branches == nil {
		branches, err := d.references(ctx, "branches")
		if err != nil {
			return nil, err
		}
		d.branches = branches
	}
	return d.branches, nil
}

// Tags lists the tags through the paginated API.
func (d *GitLabDriver) Tags(ctx context.Context) (*Refs, error) {
	if d.gitDriver != nil {
		return d.gitDriver.Tags(ctx)
	}
	if d.tags == nil {
		tags, err := d.references(ctx, "tags")
		if err != nil {
			return nil, err
		}
		d.tags = tags
	}
	return d.tags, nil
}

func (d *GitLabDriver) apiURL() string {
	return d.scheme + "://" + d.originURL + "/api/v4/projects/" + urlEncodeAll(d.namespace) + "%2F" + urlEncodeAll(d.repository)
}

// urlEncodeAll percent-encodes every byte but ASCII letters, digits, - and _.
func urlEncodeAll(s string) string {
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '-' || c == '_' {
			b.WriteByte(c)
			continue
		}
		b.WriteString("%" + strings.ToUpper(strconv.FormatUint(uint64(c)|0x100, 16)[1:]))
	}
	return b.String()
}

// references lists branches or tags, following the next link while pages come back full.
func (d *GitLabDriver) references(ctx context.Context, kind string) (*Refs, error) {
	const perPage = 100
	refs := &Refs{}
	resource := d.apiURL() + "/repository/" + kind + "?per_page=" + strconv.Itoa(perPage)
	for resource != "" {
		resp, err := d.contents(ctx, resource, false)
		if err != nil {
			return nil, err
		}
		data, err := resp.DecodeJSON()
		if err != nil {
			return nil, err
		}
		list, _ := data.(*phpjson.Array)
		for _, item := range list.Values() {
			datum, _ := item.(*phpjson.Array)
			commit, _ := datum.Value("commit").(*phpjson.Array)
			id := phpjson.ToString(commit.Value("id"))
			refs.Set(phpjson.ToString(datum.Value("name")), id)
			d.commits[id] = commit
		}
		resource = ""
		if list.Len() >= perPage {
			resource = nextPage(resp)
		}
	}
	return refs, nil
}

func (d *GitLabDriver) fetchProject(ctx context.Context) error {
	if d.projectFetched {
		return nil
	}
	resp, err := d.contents(ctx, d.apiURL(), true)
	if err != nil {
		return err
	}
	if d.project, err = resp.DecodeJSON(); err != nil {
		return err
	}
	d.projectFetched = d.project != nil
	d.isPrivate = d.projectIsset("visibility") && d.projectValue("visibility") != "public"
	return nil
}

func (d *GitLabDriver) attemptCloneFallback(ctx context.Context) error {
	if d.repoConfig.Value("allow-git-fallback") == false {
		return &RuntimeError{"Fallback to git driver disabled"}
	}
	url := d.sshURL()
	if !d.isPrivate {
		url = d.scheme + "://" + d.originURL + "/" + d.namespace + "/" + d.repository + ".git"
	}
	driver := NewGitDriver(ctx, d.env, phpjson.Pair("url", url))
	if err := driver.Initialize(ctx); err != nil {
		ui.Report(d.env.IO, ui.Normal, ui.Failure("<error>Failed to clone the "+transport.Sanitize(url)+" repository, try running in interactive mode so that you can enter your credentials</error>",
			"Can't clone "+ui.Escape(transport.Sanitize(url)), "Pico needs your credentials to read it. Run the command again in an interactive terminal to enter them."))
		return err
	}
	d.gitDriver = driver
	return nil
}

func (d *GitLabDriver) sshURL() string {
	if d.hasNonstandardOrigin {
		return "ssh://git@" + d.originURL + "/" + d.namespace + "/" + d.repository + ".git"
	}
	return "git@" + d.originURL + ":" + d.namespace + "/" + d.repository + ".git"
}

var dummyResponse = transport.Response{URL: "dummy", StatusCode: 200, Body: []byte("null")}

// contents fetches an API URL. For the project itself it checks the token sees the repository,
// then asks for credentials or falls back to git when GitLab refuses.
func (d *GitLabDriver) contents(ctx context.Context, rawURL string, fetchingRepoData bool) (*transport.Response, error) {
	resp, err := d.base.contents(ctx, rawURL)
	if err == nil && fetchingRepoData {
		resp, err = d.checkProjectAccess(ctx, resp)
	}
	failure := (*transport.TransportError)(nil)
	if !errors.As(err, &failure) {
		return resp, err
	}
	auth := d.env.auth()
	switch failure.StatusCode {
	case 401, 404:
		if !fetchingRepoData {
			return nil, err
		}
		if auth.GitLabFromConfig(ctx, d.originURL) {
			return d.base.contents(ctx, rawURL)
		}
		if auth.GitLabTokenExpired(d.originURL) && auth.RefreshGitLabToken(ctx, d.scheme, d.originURL) {
			return d.base.contents(ctx, rawURL)
		}
		if !auth.Interactive() {
			if err := d.attemptCloneFallback(ctx); err != nil {
				return nil, err
			}
			dummy := dummyResponse
			return &dummy, nil
		}
		ui.Report(d.env.IO, ui.Normal, ui.Warning("<warning>Failed to download "+d.namespace+"/"+d.repository+":"+failure.Message+"</warning>",
			"Can't read "+ui.Escape(d.namespace+"/"+d.repository), ui.Escape(failure.Message), "The repository may be private, so Pico asks for your credentials."))
		if _, err := auth.GitLabInteractive(ctx, d.scheme, d.originURL, "Your credentials are required to fetch private repository metadata (<info>"+transport.Sanitize(d.url)+"</info>)"); err != nil {
			return nil, err
		}
		return d.base.contents(ctx, rawURL)
	case 403:
		if !auth.Has(d.originURL) && auth.GitLabFromConfig(ctx, d.originURL) {
			return d.base.contents(ctx, rawURL)
		}
		if !auth.Interactive() && fetchingRepoData {
			if err := d.attemptCloneFallback(ctx); err != nil {
				return nil, err
			}
			dummy := dummyResponse
			return &dummy, nil
		}
	}
	return nil, err
}

// checkProjectAccess fails a project response that lacks a default branch, which GitLab leaves out
// for guests and anonymous requests.
func (d *GitLabDriver) checkProjectAccess(ctx context.Context, resp *transport.Response) (*transport.Response, error) {
	data, err := resp.DecodeJSON()
	if err != nil {
		return nil, err
	}
	json, _ := data.(*phpjson.Array)
	if json.Isset("default_branch") {
		return resp, nil
	}
	if json.Isset("permissions") {
		d.isPrivate = json.Value("visibility") != "public"
		moreThanGuest := false
		permissions, _ := json.Value("permissions").(*phpjson.Array)
		for _, permission := range permissions.Values() {
			level, _ := permission.(*phpjson.Array)
			if phpjson.Truthy(permission) && phpjson.ToInt(level.Value("access_level")) >= 20 {
				moreThanGuest = true
			}
		}
		if !moreThanGuest {
			ui.Report(d.env.IO, ui.Normal, ui.Warning("<warning>GitLab token with Guest or Planner only access detected</warning>",
				"GitLab token can't read code", "It has Guest or Planner access only, so Pico clones the repository instead."))
			if err := d.attemptCloneFallback(ctx); err != nil {
				return nil, err
			}
			dummy := dummyResponse
			return &dummy, nil
		}
	}
	if json.Value("repository_access_level") == "disabled" {
		return nil, &transport.TransportError{Message: "The GitLab repository is disabled in the project", StatusCode: 400}
	}
	if phpjson.Truthy(json.Value("id")) {
		d.isPrivate = false
	}
	return nil, &transport.TransportError{Message: "GitLab API seems to not be authenticated as it did not return a default_branch", StatusCode: 401}
}

// SupportsGitLab is GitLabDriver::supports: a URL on one of the gitlab-domains.
func SupportsGitLab(_ context.Context, env *Env, rawURL string, _ bool) (bool, error) {
	m := matchGitLabURL(rawURL)
	if m == nil {
		return false, nil
	}
	_, _, ok := determineGitLabOrigin(env.strings("gitlab-domains"), m.domain, strings.Split(m.parts, "/"), m.port)
	return ok, nil
}
