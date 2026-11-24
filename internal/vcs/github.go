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
	"github.com/WendellAdriel/pico/internal/phpurl"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// GitHubDriver reads a GitHub repository through the REST API, or through a git clone when the API
// is turned off or the repository is private and nobody can enter credentials.
type GitHubDriver struct {
	base
	owner            string
	repository       string
	tags             *Refs
	branches         *Refs
	rootIdentifier   string
	repoData         *phpjson.Array
	hasIssues        bool
	isPrivate        bool
	isArchived       bool
	funding          *phpjson.Array
	fundingFetched   bool
	allowGitFallback bool
	gitDriver        *GitDriver
}

var (
	githubURL     = lazyregexp.New(`^(?:(?:https?|git)://([^/]+)/|git@([^:]+):/?)([^/]+)/([^/]+?)(?:\.git|/)?\n?$`)
	githubSupport = lazyregexp.New(`^((?:https?|git)://([^/]+)/|git@([^:]+):/?)([^/]+)/([^/]+?)(?:\.git|/)?\n?$`)
	wwwPrefix     = lazyregexp.New(`^[wW][wW][wW]\.`)
	nextLink      = lazyregexp.New(`<(.+?)>; *rel="next"`)
)

// NewGitHubDriver configures a GitHub driver for repoConfig's url.
func NewGitHubDriver(_ context.Context, env *Env, repoConfig *phpjson.Array) *GitHubDriver {
	d := &GitHubDriver{base: newBase(env, repoConfig), allowGitFallback: true}
	d.self = d
	return d
}

// Initialize reads the owner and name from the URL, then the repository data from the API.
func (d *GitHubDriver) Initialize(ctx context.Context) error {
	m := githubURL.FindStringSubmatch(d.url)
	if m == nil {
		return &ArgumentError{"The GitHub repository URL " + transport.Sanitize(d.url) + " is invalid."}
	}
	d.owner, d.repository = m[3], m[4]
	d.originURL = strings.ToLower(firstNonEmptyGroup(m, 1, 2))
	if d.originURL == "www.github.com" {
		d.originURL = "github.com"
	}
	repoDir, err := d.env.Config.Get("cache-repo-dir", 0)
	if err != nil {
		return err
	}
	readOnly, _ := d.env.Config.Get("cache-read-only", 0)
	d.cache = cache.New(d.env.IO, phpjson.ToString(repoDir)+"/"+d.originURL+"/"+d.owner+"/"+d.repository, cache.DefaultAllowlist, phpjson.Truthy(readOnly))
	if fallback, ok := d.repoConfig.GetString("allow-git-fallback"); ok && fallback == false {
		d.allowGitFallback = false
	}
	useAPI, _ := d.env.Config.Get("use-github-api", 0)
	if useAPI == false || phpjson.Truthy(get(d.repoConfig, "no-api")) {
		return d.setupGitDriver(ctx, d.url)
	}
	return d.fetchRootIdentifier(ctx)
}

// firstNonEmptyGroup is $match[a] ?? $match[b] for groups PCRE leaves unset when they do not take part.
func firstNonEmptyGroup(m []string, a, b int) string {
	if m[a] != "" {
		return m[a]
	}
	return m[b]
}

func (d *GitHubDriver) repositoryURL() string {
	return "https://" + d.originURL + "/" + d.owner + "/" + d.repository
}

// RootIdentifier is the repository's default branch.
func (d *GitHubDriver) RootIdentifier(ctx context.Context) (string, error) {
	if d.gitDriver != nil {
		return d.gitDriver.RootIdentifier(ctx)
	}
	return d.rootIdentifier, nil
}

// URL is the repository's https clone URL.
func (d *GitHubDriver) URL() string {
	if d.gitDriver != nil {
		return d.gitDriver.URL()
	}
	return d.repositoryURL() + ".git"
}

func (d *GitHubDriver) apiURL() string {
	if d.originURL == "github.com" {
		return "https://api.github.com"
	}
	return "https://" + d.originURL + "/api/v3"
}

func (d *GitHubDriver) repoAPI() string {
	return d.apiURL() + "/repos/" + d.owner + "/" + d.repository
}

// Source is the git source at identifier; private repositories clone over ssh.
func (d *GitHubDriver) Source(identifier string) *phpjson.Array {
	if d.gitDriver != nil {
		return d.gitDriver.Source(identifier)
	}
	url := d.URL()
	if d.isPrivate {
		url = d.sshURL()
	}
	source := phpjson.NewArray()
	source.SetString("type", "git")
	source.SetString("url", url)
	source.SetString("reference", identifier)
	return source
}

// Dist is the API's zipball of identifier, even when the git fallback reads the repository.
func (d *GitHubDriver) Dist(_ context.Context, identifier string) (*phpjson.Array, error) {
	dist := phpjson.NewArray()
	dist.SetString("type", "zip")
	dist.SetString("url", d.repoAPI()+"/zipball/"+identifier)
	dist.SetString("reference", identifier)
	dist.SetString("shasum", "")
	return dist, nil
}

// ComposerInformation is the composer.json at identifier with the support, abandoned and funding
// data GitHub knows about filled in.
func (d *GitHubDriver) ComposerInformation(ctx context.Context, identifier string) (*phpjson.Array, error) {
	if d.gitDriver != nil {
		return d.gitDriver.ComposerInformation(ctx, identifier)
	}
	if info, ok := d.infoCache[identifier]; ok {
		return info, nil
	}
	composer, err := d.cachedComposerInformation(ctx, identifier)
	if err != nil {
		return nil, err
	}
	if composer != nil {
		if err := d.addGitHubData(ctx, composer, identifier); err != nil {
			return nil, err
		}
	}
	d.infoCache[identifier] = composer
	return composer, nil
}

func (d *GitHubDriver) addGitHubData(ctx context.Context, composer *phpjson.Array, identifier string) error {
	support, _ := composer.GetString("support")
	supportArray, isArray := support.(*phpjson.Array)
	if support != nil && !isArray {
		supportArray = phpjson.NewArray()
		composer.SetString("support", supportArray)
	}
	if !supportArray.Isset("source") {
		label, err := d.label(ctx, identifier)
		if err != nil {
			return err
		}
		if supportArray == nil {
			supportArray = phpjson.NewArray()
			composer.SetString("support", supportArray)
		}
		supportArray.SetString("source", d.repositoryURL()+"/tree/"+label)
	}
	if !supportArray.Isset("issues") && d.hasIssues {
		supportArray.SetString("issues", d.repositoryURL()+"/issues")
	}
	if !composer.Isset("abandoned") && d.isArchived {
		composer.SetString("abandoned", true)
	}
	if !composer.Isset("funding") {
		funding, err := d.fundingInfo(ctx)
		if err != nil {
			return err
		}
		if funding.Len() > 0 {
			composer.SetString("funding", funding)
		}
	}
	return nil
}

// label is the tag, else the branch, pointing at identifier, else identifier itself.
func (d *GitHubDriver) label(ctx context.Context, identifier string) (string, error) {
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

// fundingInfo reads the repository's FUNDING.yml, or its owner's, into composer.json funding entries.
func (d *GitHubDriver) fundingInfo(ctx context.Context) (*phpjson.Array, error) {
	if d.fundingFetched {
		return d.funding, nil
	}
	d.fundingFetched = true
	if d.originURL != "github.com" {
		return nil, nil
	}
	funding := ""
	for _, file := range []string{d.repoAPI() + "/contents/.github/FUNDING.yml", d.apiURL() + "/repos/" + d.owner + "/.github/contents/FUNDING.yml"} {
		resp, err := d.env.Downloader.Get(ctx, file, transport.Options{NoAuthRetry: true})
		if transportErr := (*transport.TransportError)(nil); errors.As(err, &transportErr) {
			continue
		}
		if err != nil {
			return nil, err
		}
		data, err := resp.DecodeJSON()
		if err != nil {
			return nil, err
		}
		response, _ := data.(*phpjson.Array)
		decoded, ok := decodeContents(response)
		if !ok || decoded == "" {
			continue
		}
		funding = decoded
		break
	}
	if !phpjson.Truthy(funding) {
		return nil, nil
	}
	d.funding = d.parseFunding(funding)
	return d.funding, nil
}

var (
	fundingEntry     = lazyregexp.New(`^(\w+)[\t\n\v\f\r ]*:[\t\n\v\f\r ]*(.+)$`)
	fundingList      = lazyregexp.New(`^\[(.*?)\](?:[\t\n\v\f\r ]*#.*)?$`)
	fundingListSplit = lazyregexp.New(`['"]?[\t\n\v\f\r ]*,[\t\n\v\f\r ]*['"]?`)
	fundingValue     = lazyregexp.New(`^([^#].*?)(?:[\t\n\v\f\r ]+#.*)?$`)
	fundingDash      = lazyregexp.New(`^-[\t\n\v\f\r ]*(.+)(?:[\t\n\v\f\r ]+#.*)?$`)
	fundingComma     = lazyregexp.New(`^(.+),(?:[\t\n\v\f\r ]*#.*)?$`)
	lineBreak        = lazyregexp.New(`\r?\n`)
	bareDomain       = lazyregexp.New(`^[a-z0-9-]+\.[a-z]{2,3}\n?$`)
)

// fundingURLs maps a FUNDING.yml platform to the URL prefix its entries get, and whether only the
// entry's basename is kept.
var fundingURLs = map[string]struct {
	prefix   string
	basename bool
}{
	"community_bridge": {"https://funding.communitybridge.org/projects/", true},
	"github":           {"https://github.com/", true},
	"issuehunt":        {"https://issuehunt.io/r/", false},
	"ko_fi":            {"https://ko-fi.com/", true},
	"liberapay":        {"https://liberapay.com/", true},
	"open_collective":  {"https://opencollective.com/", true},
	"patreon":          {"https://www.patreon.com/", true},
	"tidelift":         {"https://tidelift.com/funding/github/", false},
	"polar":            {"https://polar.sh/", true},
	"buy_me_a_coffee":  {"https://www.buymeacoffee.com/", true},
	"thanks_dev":       {"https://thanks.dev/", false},
	"otechie":          {"https://otechie.com/", true},
}

// parseFunding reads FUNDING.yml line by line with Composer's patterns rather than as YAML. Composer's
// "key: #" branch is left out: the entry pattern already takes those lines.
func (d *GitHubDriver) parseFunding(funding string) *phpjson.Array {
	result := phpjson.NewArray()
	add := func(typ, url string) {
		result.Append(phpjson.Pair("type", typ))
		item, _ := result.Get(phpjson.IntKey(int64(result.Len() - 1)))
		item.(*phpjson.Array).SetString("url", strings.Trim(url, `"' `))
	}
	key, hasKey := "", false
	for _, line := range lineBreak.Split(funding, -1) {
		line = strings.Trim(line, phpTrimChars)
		if m := fundingEntry.FindStringSubmatch(line); m != nil {
			if m[2] == "[" {
				key, hasKey = m[1], true
				continue
			}
			if list := fundingList.FindStringSubmatch(m[2]); list != nil {
				for _, item := range fundingListSplit.Split(list[1], -1) {
					add(m[1], strings.Trim(item, phpTrimChars))
				}
			} else if value := fundingValue.FindStringSubmatch(m[2]); value != nil {
				add(m[1], value[1])
			}
			hasKey = false
			continue
		}
		if !hasKey {
			continue
		}
		if m := fundingDash.FindStringSubmatch(line); m != nil {
			add(key, m[1])
		} else if m := fundingComma.FindStringSubmatch(line); m != nil {
			add(key, m[1])
		} else if line == "]" {
			hasKey = false
		}
	}
	for _, k := range result.Keys() {
		entry, _ := result.Get(k)
		item := entry.(*phpjson.Array)
		typ, url := phpjson.ToString(get(item, "type")), phpjson.ToString(get(item, "url"))
		if target, ok := fundingURLs[typ]; ok {
			if target.basename {
				url = phpBasename(url)
			}
			item.SetString("url", target.prefix+url)
			continue
		}
		if typ != "custom" {
			continue
		}
		bits := phpurl.Parse(url)
		switch {
		case bits == nil:
			result.Delete(k)
		case bits.Scheme != nil || bits.Host != nil:
		case bareDomain.MatchString(url):
			item.SetString("url", "https://"+url)
		default:
			ui.Report(d.env.IO, ui.Normal, ui.Warning("<warning>Funding URL "+url+" not in a supported format.</warning>",
				"Funding link skipped", ui.Escape(url+" is not a GitHub funding format Pico knows.")))
			result.Delete(k)
		}
	}
	return result
}

const phpTrimChars = " \t\n\r\x00\x0B"

// phpBasename is PHP's basename on a POSIX system: the last path segment, trailing slashes ignored.
func phpBasename(path string) string {
	path = strings.TrimRight(path, "/")
	return path[strings.LastIndexByte(path, '/')+1:]
}

// base64Decode is PHP's non-strict base64_decode: characters outside the alphabet are skipped and a
// lone trailing character is dropped.
func base64Decode(s string) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var out []byte
	var acc, n uint
	for i := range len(s) {
		v := strings.IndexByte(alphabet, s[i])
		if v < 0 {
			continue
		}
		acc = acc<<6 | uint(v)
		n += 6
		if n >= 8 {
			n -= 8
			out = append(out, byte(acc>>n)) // #nosec G115 -- acc holds at most n+8 bits here.
			acc &= 1<<n - 1
		}
	}
	return string(out)
}

// FileContent reads file at identifier through the contents API, or the blob API for files over 1MB.
func (d *GitHubDriver) FileContent(ctx context.Context, file, identifier string) (*string, error) {
	if d.gitDriver != nil {
		return d.gitDriver.FileContent(ctx, file, identifier)
	}
	resource, err := d.decoded(ctx, d.repoAPI()+"/contents/"+file+"?ref="+phpurl.URLEncode(identifier))
	if err != nil {
		return nil, err
	}
	if content := get(resource, "content"); (content == nil || content == "") && get(resource, "encoding") == "none" && resource.Isset("git_url") {
		if resource, err = d.decoded(ctx, phpjson.ToString(get(resource, "git_url"))); err != nil {
			return nil, err
		}
	}
	content, ok := decodeContents(resource)
	if !ok {
		return nil, &RuntimeError{"Could not retrieve " + file + " for " + identifier}
	}
	return &content, nil
}

// decodeContents is decodeContentsResponse: the file a contents API response holds, or false for one
// that is not a base64-encoded file, such as a directory listing or a symlink GitHub did not resolve.
func decodeContents(resource *phpjson.Array) (string, bool) {
	if resource == nil || !resource.Isset("content") || get(resource, "encoding") != "base64" {
		return "", false
	}
	return base64Decode(phpjson.ToString(get(resource, "content"))), true
}

func (d *GitHubDriver) decoded(ctx context.Context, rawURL string) (*phpjson.Array, error) {
	resp, err := d.contents(ctx, rawURL, false)
	if err != nil {
		return nil, err
	}
	data, err := resp.DecodeJSON()
	if err != nil {
		return nil, err
	}
	resource, _ := data.(*phpjson.Array)
	return resource, nil
}

// ChangeDate is the committer date of identifier.
func (d *GitHubDriver) ChangeDate(ctx context.Context, identifier string) (*time.Time, error) {
	if d.gitDriver != nil {
		return d.gitDriver.ChangeDate(ctx, identifier)
	}
	commit, err := d.decoded(ctx, d.repoAPI()+"/commits/"+phpurl.URLEncode(identifier))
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

// Tags lists every tag through the paginated tags API.
func (d *GitHubDriver) Tags(ctx context.Context) (*Refs, error) {
	if d.gitDriver != nil {
		return d.gitDriver.Tags(ctx)
	}
	if d.tags == nil {
		tags, err := d.pages(ctx, d.repoAPI()+"/tags?per_page=100", func(refs *Refs, item *phpjson.Array) {
			refs.Set(phpjson.ToString(get(item, "name")), phpjson.ToString(phpjson.Path(item, "commit", "sha")))
		})
		if err != nil {
			return nil, err
		}
		d.tags = tags
	}
	return d.tags, nil
}

// Branches lists every branch but gh-pages through the paginated refs API.
func (d *GitHubDriver) Branches(ctx context.Context) (*Refs, error) {
	if d.gitDriver != nil {
		return d.gitDriver.Branches(ctx)
	}
	if d.branches == nil {
		branches, err := d.pages(ctx, d.repoAPI()+"/git/refs/heads?per_page=100", func(refs *Refs, item *phpjson.Array) {
			ref := phpjson.ToString(get(item, "ref"))
			name := ""
			if len(ref) > 11 {
				name = ref[11:]
			}
			if name != "gh-pages" {
				refs.Set(name, phpjson.ToString(phpjson.Path(item, "object", "sha")))
			}
		})
		if err != nil {
			return nil, err
		}
		d.branches = branches
	}
	return d.branches, nil
}

// pages collects refs from resource and every page its Link headers point to next.
func (d *GitHubDriver) pages(ctx context.Context, resource string, add func(*Refs, *phpjson.Array)) (*Refs, error) {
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
		if list, ok := data.(*phpjson.Array); ok {
			for _, item := range list.Values() {
				entry, _ := item.(*phpjson.Array)
				add(refs, entry)
			}
		}
		resource = nextPage(resp)
	}
	return refs, nil
}

func nextPage(resp *transport.Response) string {
	header, _ := resp.Header("link")
	for _, link := range strings.Split(header, ",") {
		if m := nextLink.FindStringSubmatch(link); m != nil {
			return m[1]
		}
	}
	return ""
}

// SupportsGitHub is GitHubDriver::supports: a GitHub-shaped URL on one of the github-domains.
func SupportsGitHub(_ context.Context, env *Env, rawURL string, _ bool) (bool, error) {
	m := githubSupport.FindStringSubmatch(rawURL)
	if m == nil {
		return false, nil
	}
	origin := strings.ToLower(wwwPrefix.ReplaceAllString(firstNonEmptyGroup(m, 2, 3), ""))
	return slices.Contains(env.strings("github-domains"), origin), nil
}

func (d *GitHubDriver) sshURL() string {
	if strings.Contains(d.originURL, ":") {
		return "ssh://git@" + d.originURL + "/" + d.owner + "/" + d.repository + ".git"
	}
	return "git@" + d.originURL + ":" + d.owner + "/" + d.repository + ".git"
}

// contents fetches an API URL, asking for credentials or falling back to git when GitHub refuses.
// A nil body in the response means the git fallback took over.
func (d *GitHubDriver) contents(ctx context.Context, rawURL string, fetchingRepoData bool) (*transport.Response, error) {
	resp, err := d.base.contents(ctx, rawURL)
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
		if auth.GitHubOAuth(ctx, d.originURL) {
			return d.base.contents(ctx, rawURL)
		}
		if !auth.Interactive() {
			if err := d.attemptCloneFallback(ctx); err != nil {
				return nil, err
			}
			return &transport.Response{URL: "dummy", StatusCode: 200, Body: []byte("null")}, nil
		}
		headers := failure.Headers
		var issued, needed []string
		if scopes, ok := transport.FindHeader(headers, "X-OAuth-Scopes"); ok {
			issued = strings.Split(scopes, " ")
		}
		if scopes, ok := transport.FindHeader(headers, "X-Accepted-OAuth-Scopes"); ok {
			needed = strings.Split(scopes, " ")
		}
		missing := slices.ContainsFunc(needed, func(s string) bool { return !slices.Contains(issued, s) })
		if len(headers) == 0 || len(needed) == 0 || missing {
			if _, err := auth.GitHubInteractive(ctx, d.originURL, "Your GitHub credentials are required to fetch private repository metadata (<info>"+transport.Sanitize(d.url)+"</info>)"); err != nil {
				return nil, err
			}
		}
		return d.base.contents(ctx, rawURL)
	case 403:
		if !auth.Has(d.originURL) && auth.GitHubOAuth(ctx, d.originURL) {
			return d.base.contents(ctx, rawURL)
		}
		rateLimited := transport.IsRateLimited(failure.Headers)
		if !auth.Interactive() && fetchingRepoData {
			if cloneErr := d.attemptCloneFallback(ctx); cloneErr != nil {
				if rateLimited {
					d.writeRateLimitError(failure)
				}
				return nil, cloneErr
			}
			return &transport.Response{URL: "dummy", StatusCode: 200, Body: []byte("null")}, nil
		}
		if !auth.Has(d.originURL) {
			if !auth.Interactive() {
				d.writeRateLimitError(failure)
				return nil, err
			}
			if _, err := auth.GitHubInteractive(ctx, d.originURL, "API limit exhausted. Enter your GitHub credentials to get a larger API limit (<info>"+transport.Sanitize(d.url)+"</info>)"); err != nil {
				return nil, err
			}
			return d.base.contents(ctx, rawURL)
		}
		if rateLimited {
			d.writeRateLimitError(failure)
		}
	}
	return nil, err
}

func (d *GitHubDriver) fetchRootIdentifier(ctx context.Context) error {
	if d.repoData.Len() > 0 {
		return nil
	}
	resp, err := d.contents(ctx, d.repoAPI(), true)
	if err == nil {
		var data any
		data, err = resp.DecodeJSON()
		d.repoData, _ = data.(*phpjson.Array)
	} else if transport.StatusCode(err) == 499 {
		err = d.attemptCloneFallback(ctx)
	}
	if err != nil {
		return err
	}
	if d.repoData == nil && d.gitDriver != nil {
		return nil
	}
	d.owner = phpjson.ToString(phpjson.Path(d.repoData, "owner", "login"))
	d.repository = phpjson.ToString(get(d.repoData, "name"))
	d.isPrivate = phpjson.Truthy(get(d.repoData, "private"))
	switch {
	case d.repoData.Isset("default_branch"):
		d.rootIdentifier = phpjson.ToString(get(d.repoData, "default_branch"))
	case d.repoData.Isset("master_branch"):
		d.rootIdentifier = phpjson.ToString(get(d.repoData, "master_branch"))
	default:
		d.rootIdentifier = "master"
	}
	d.hasIssues = phpjson.Truthy(get(d.repoData, "has_issues"))
	d.isArchived = phpjson.Truthy(get(d.repoData, "archived"))
	return nil
}

func (d *GitHubDriver) writeRateLimitError(failure *transport.TransportError) {
	if !d.env.auth().Has(d.originURL) {
		ui.Report(d.env.IO, ui.Normal, ui.Failure("<error>GitHub API limit exhausted. Failed to get metadata for the "+transport.Sanitize(d.url)+
			" repository, try running in interactive mode so that you can enter your GitHub credentials to increase the API limit</error>",
			"GitHub API limit reached", ui.Escape("Pico can't read "+transport.Sanitize(d.url)+"."),
			"A GitHub token raises the limit. Run the command again in an interactive terminal to enter one."))
		return
	}
	limit, reset := transport.RateLimit(failure.Headers)
	if _, err := strconv.Atoi(limit); err != nil {
		limit = "0"
	}
	ui.Report(d.env.IO, ui.Normal, ui.Failure("<error>GitHub API limit ("+limit+" calls/hr) is exhausted. You are already authorized so you have to wait until "+reset+" before doing more requests</error>",
		"GitHub API limit reached", ui.Escape("Your token allows "+limit+" calls an hour. The limit resets at "+reset+".")))
}

// attemptCloneFallback reads a repository the API hid, possibly as private, by cloning it over ssh.
func (d *GitHubDriver) attemptCloneFallback(ctx context.Context) error {
	if !d.allowGitFallback {
		return &RuntimeError{"Fallback to git driver disabled"}
	}
	d.isPrivate = true
	if err := d.setupGitDriver(ctx, d.sshURL()); err != nil {
		d.gitDriver = nil
		ui.Report(d.env.IO, ui.Normal, ui.Failure("<error>Failed to clone the "+d.sshURL()+" repository, try running in interactive mode so that you can enter your GitHub credentials</error>",
			"Can't clone "+ui.Escape(d.sshURL()), "Pico needs your GitHub credentials to read it. Run the command again in an interactive terminal to enter them."))
		return err
	}
	return nil
}

func (d *GitHubDriver) setupGitDriver(ctx context.Context, url string) error {
	if !d.allowGitFallback {
		return &RuntimeError{"Fallback to git driver disabled"}
	}
	driver := NewGitDriver(ctx, d.env, phpjson.Pair("url", url))
	if err := driver.Initialize(ctx); err != nil {
		return err
	}
	d.gitDriver = driver
	return nil
}
