package vcs

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/cache"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpurl"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// ForgejoDriver reads a Forgejo repository, such as one on Codeberg, through the v1 API, or through
// a git clone when the API refuses and nobody can enter credentials.
type ForgejoDriver struct {
	base
	owner      string
	repository string
	apiURL     string
	repoData   *forgejoRepository
	gitDriver  *GitDriver
	tags       *Refs
	branches   *Refs
}

// forgejoRepository is ForgejoRepositoryData: the repository fields the driver uses.
type forgejoRepository struct {
	htmlURL, httpCloneURL, sshURL, defaultBranch string
	isPrivate, hasIssues, isArchived             bool
}

var forgejoURL = lazyregexp.New(`^(?:(?:https?|git)://([^/]+)/|git@([^:]+):/?)([^/]+)/([^/]+?)(?:\.git|/)?\n?$`)

// parseForgejoURL is ForgejoUrl::tryFrom: the owner, repository and lowercased host of a URL.
func parseForgejoURL(rawURL string) (owner, repository, origin string, ok bool) {
	m := forgejoURL.FindStringSubmatch(rawURL)
	if m == nil {
		return "", "", "", false
	}
	return m[3], m[4], strings.ToLower(firstNonEmptyGroup(m, 1, 2)), true
}

// NewForgejoDriver configures a Forgejo driver for repoConfig's url.
func NewForgejoDriver(_ context.Context, env *Env, repoConfig *phpjson.Array) *ForgejoDriver {
	d := &ForgejoDriver{base: newBase(env, repoConfig)}
	d.self = d
	return d
}

// Initialize reads the owner and name from the URL and fetches the repository data.
func (d *ForgejoDriver) Initialize(ctx context.Context) error {
	owner, repository, origin, ok := parseForgejoURL(d.url)
	if !ok {
		return &ArgumentError{"This is not a valid Forgejo URL: " + d.url}
	}
	d.owner, d.repository, d.originURL = owner, repository, origin
	d.apiURL = "https://" + origin + "/api/v1/repos/" + owner + "/" + repository
	repoDir, err := d.env.Config.Get("cache-repo-dir", 0)
	if err != nil {
		return err
	}
	readOnly, _ := d.env.Config.Get("cache-read-only", 0)
	d.cache = cache.New(d.env.IO, phpjson.ToString(repoDir)+"/"+d.originURL+"/"+owner+"/"+repository, cache.DefaultAllowlist, phpjson.Truthy(readOnly))
	return d.fetchRepositoryData(ctx)
}

func (d *ForgejoDriver) fetchRepositoryData(ctx context.Context) error {
	resp, err := d.contents(ctx, d.apiURL, true)
	if err != nil {
		return err
	}
	decoded, err := resp.DecodeJSON()
	if err != nil {
		return err
	}
	data, _ := decoded.(*phpjson.Array)
	str := func(key string) string { return phpjson.ToString(data.Value(key)) }
	d.repoData = &forgejoRepository{
		htmlURL: str("html_url"), httpCloneURL: str("clone_url"), sshURL: str("ssh_url"), defaultBranch: str("default_branch"),
		isPrivate: phpjson.Truthy(data.Value("private")), hasIssues: phpjson.Truthy(data.Value("has_issues")), isArchived: phpjson.Truthy(data.Value("archived")),
	}
	return nil
}

// FileContent reads file at identifier through the contents API, or the blob API for large files.
func (d *ForgejoDriver) FileContent(ctx context.Context, file, identifier string) (*string, error) {
	if d.gitDriver != nil {
		return d.gitDriver.FileContent(ctx, file, identifier)
	}
	decoded, err := d.decoded(ctx, d.apiURL+"/contents/"+file+"?ref="+phpurl.URLEncode(identifier))
	if err != nil {
		return nil, err
	}
	resource, _ := decoded.(*phpjson.Array)
	if resource != nil && resource.Len() == 0 {
		empty := "[]"
		return &empty, nil
	}
	if content := resource.Value("content"); (content == nil || content == "") && resource.Value("encoding") == "none" && resource.Isset("git_url") {
		if decoded, err = d.decoded(ctx, phpjson.ToString(resource.Value("git_url"))); err != nil {
			return nil, err
		}
		resource, _ = decoded.(*phpjson.Array)
	}
	content, valid := base64DecodeStrict(phpjson.ToString(resource.Value("content")))
	if !resource.Isset("content") || resource.Value("encoding") != "base64" || !valid {
		return nil, &RuntimeError{"Could not retrieve " + file + " for " + identifier}
	}
	return &content, nil
}

func (d *ForgejoDriver) decoded(ctx context.Context, rawURL string) (any, error) {
	resp, err := d.contents(ctx, rawURL, false)
	if err != nil {
		return nil, err
	}
	return resp.DecodeJSON()
}

// ChangeDate is the committer date of identifier.
func (d *ForgejoDriver) ChangeDate(ctx context.Context, identifier string) (*time.Time, error) {
	if d.gitDriver != nil {
		return d.gitDriver.ChangeDate(ctx, identifier)
	}
	commit, err := d.decoded(ctx, d.apiURL+"/git/commits/"+phpurl.URLEncode(identifier)+"?verification=false&files=false")
	if err != nil {
		return nil, err
	}
	raw := phpjson.ToString(phpjson.Path(commit, "commit", "committer", "date"))
	date, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, &RuntimeError{"DateTimeImmutable::__construct(): Failed to parse time string (" + raw + ")"}
	}
	return &date, nil
}

// RootIdentifier is the repository's default branch.
func (d *ForgejoDriver) RootIdentifier(ctx context.Context) (string, error) {
	if d.gitDriver != nil {
		return d.gitDriver.RootIdentifier(ctx)
	}
	return d.repoData.defaultBranch, nil
}

// Branches lists the branches through the paginated API.
func (d *ForgejoDriver) Branches(ctx context.Context) (*Refs, error) {
	if d.gitDriver != nil {
		return d.gitDriver.Branches(ctx)
	}
	if d.branches == nil {
		branches, err := d.pages(ctx, d.apiURL+"/branches?per_page=100", "id")
		if err != nil {
			return nil, err
		}
		d.branches = branches
	}
	return d.branches, nil
}

// Tags lists the tags through the paginated API.
func (d *ForgejoDriver) Tags(ctx context.Context) (*Refs, error) {
	if d.gitDriver != nil {
		return d.gitDriver.Tags(ctx)
	}
	if d.tags == nil {
		tags, err := d.pages(ctx, d.apiURL+"/tags?per_page=100", "sha")
		if err != nil {
			return nil, err
		}
		d.tags = tags
	}
	return d.tags, nil
}

// pages collects name to commit[idKey] from resource and the pages its Link headers point to.
func (d *ForgejoDriver) pages(ctx context.Context, resource, idKey string) (*Refs, error) {
	refs := &Refs{}
	for resource != "" {
		resp, err := d.contents(ctx, resource, false)
		if err != nil {
			return nil, err
		}
		data, err := resp.DecodeJSON()
		if err != nil {
			return nil, err
		}
		if data == nil {
			break
		}
		list, _ := data.(*phpjson.Array)
		for _, item := range list.Values() {
			refs.Set(phpjson.ToString(asArray(item).Value("name")), phpjson.ToString(phpjson.Path(item, "commit", idKey)))
		}
		resource = nextPage(resp)
	}
	return refs, nil
}

func asArray(v any) *phpjson.Array {
	a, _ := v.(*phpjson.Array)
	return a
}

// Dist is the API's zip archive of identifier, even when the git fallback reads the repository.
func (d *ForgejoDriver) Dist(_ context.Context, identifier string) (*phpjson.Array, error) {
	dist := phpjson.NewArray()
	dist.SetString("type", "zip")
	dist.SetString("url", d.apiURL+"/archive/"+identifier+".zip")
	dist.SetString("reference", identifier)
	dist.SetString("shasum", "")
	return dist, nil
}

// ComposerInformation is the composer.json at identifier with the support and abandoned data
// Forgejo knows about filled in.
func (d *ForgejoDriver) ComposerInformation(ctx context.Context, identifier string) (*phpjson.Array, error) {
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
	if !supportArray.Isset("source") {
		source, err := d.sourceURL(ctx, identifier)
		if err != nil {
			return nil, err
		}
		setSupport("source", source)
	}
	if !supportArray.Isset("issues") && d.repoData.hasIssues {
		setSupport("issues", d.repoData.htmlURL+"/issues")
	}
	if !composer.Isset("abandoned") && d.repoData.isArchived {
		composer.SetString("abandoned", true)
	}
	d.infoCache[identifier] = composer
	return composer, nil
}

// sourceURL links to the tag, else the branch, pointing at identifier, else to the commit.
func (d *ForgejoDriver) sourceURL(ctx context.Context, identifier string) (string, error) {
	for _, kind := range []struct {
		list func(context.Context) (*Refs, error)
		path string
	}{{d.Tags, "/tag/"}, {d.Branches, "/branch/"}} {
		refs, err := kind.list(ctx)
		if err != nil {
			return "", err
		}
		for _, name := range refs.Names() {
			if id, _ := refs.Get(name); id == identifier {
				return d.repoData.htmlURL + kind.path + name, nil
			}
		}
	}
	return d.repoData.htmlURL + "/commit/" + identifier, nil
}

// Source is the git source at identifier; private repositories clone over ssh.
func (d *ForgejoDriver) Source(identifier string) *phpjson.Array {
	if d.gitDriver != nil {
		return d.gitDriver.Source(identifier)
	}
	source := phpjson.NewArray()
	source.SetString("type", "git")
	source.SetString("url", d.URL())
	source.SetString("reference", identifier)
	return source
}

// URL is the clone URL: ssh for private repositories, https otherwise.
func (d *ForgejoDriver) URL() string {
	if d.gitDriver != nil {
		return d.gitDriver.URL()
	}
	if d.repoData.isPrivate {
		return d.repoData.sshURL
	}
	return d.repoData.httpCloneURL
}

// SupportsForgejo is ForgejoDriver::supports: a repository URL on one of the forgejo-domains.
func SupportsForgejo(_ context.Context, env *Env, rawURL string, _ bool) (bool, error) {
	_, _, origin, ok := parseForgejoURL(rawURL)
	return ok && slices.Contains(env.strings("forgejo-domains"), origin), nil
}

func (d *ForgejoDriver) sshURL() string {
	return "git@" + d.originURL + ":" + d.owner + "/" + d.repository + ".git"
}

// contents fetches an API URL, asking for a token or falling back to git when Forgejo refuses the
// repository itself.
func (d *ForgejoDriver) contents(ctx context.Context, rawURL string, fetchingRepoData bool) (*transport.Response, error) {
	resp, err := d.base.contents(ctx, rawURL)
	failure := (*transport.TransportError)(nil)
	if !errors.As(err, &failure) {
		return resp, err
	}
	switch failure.StatusCode {
	case 401, 403, 404, 429:
	default:
		return nil, err
	}
	if !fetchingRepoData {
		return nil, err
	}
	auth := d.env.auth()
	if !auth.Interactive() {
		if err := d.attemptCloneFallback(ctx); err != nil {
			return nil, err
		}
		dummy := dummyResponse
		return &dummy, nil
	}
	message := ""
	if failure.StatusCode == 429 {
		message = "API limit exhausted. Enter your Forgejo credentials to get a larger API limit (<info>" + transport.Sanitize(d.url) + "</info>)"
	}
	if !auth.Has(d.originURL) {
		authorized, authErr := auth.ForgejoInteractive(ctx, d.originURL, message)
		if authErr != nil {
			return nil, authErr
		}
		if authorized {
			return d.base.contents(ctx, rawURL)
		}
	}
	return nil, err
}

func (d *ForgejoDriver) attemptCloneFallback(ctx context.Context) error {
	if d.repoConfig.Value("allow-git-fallback") == false {
		return &RuntimeError{"Fallback to git driver disabled"}
	}
	driver := NewGitDriver(ctx, d.env, phpjson.Pair("url", d.sshURL()))
	if err := driver.Initialize(ctx); err != nil {
		ui.Report(d.env.IO, ui.Normal, ui.Failure("<error>Failed to clone the "+d.sshURL()+" repository, try running in interactive mode so that you can enter your Forgejo credentials</error>",
			"Can't clone "+ui.Escape(d.sshURL()), "Pico needs your Forgejo credentials to read it. Run the command again in an interactive terminal to enter them."))
		return err
	}
	d.gitDriver = driver
	return nil
}

// base64DecodeStrict is PHP's base64_decode in strict mode: whitespace is skipped, but any other
// character outside the alphabet, data after padding, or wrong padding fails.
func base64DecodeStrict(s string) (string, bool) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var out []byte
	var acc, n uint
	count, padding := 0, 0
	for i := range len(s) {
		c := s[i]
		if c == '=' {
			padding++
			continue
		}
		v := strings.IndexByte(alphabet, c)
		if v < 0 {
			if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
				continue
			}
			return "", false
		}
		if padding > 0 {
			return "", false
		}
		count++
		acc = acc<<6 | uint(v)
		n += 6
		if n >= 8 {
			n -= 8
			out = append(out, byte(acc>>n)) // #nosec G115 -- acc holds at most n+8 bits here.
			acc &= 1<<n - 1
		}
	}
	if count%4 == 1 || padding > 0 && (padding > 2 || (count+padding)%4 != 0) {
		return "", false
	}
	return string(out), true
}
