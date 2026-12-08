package vcs

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/cache"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// BitbucketDriver is GitBitbucketDriver: a Bitbucket Cloud git repository read through the 2.0
// API, or through a git clone when the API refuses and nobody can enter credentials.
type BitbucketDriver struct {
	base
	owner          string
	repository     string
	hasIssues      bool
	rootIdentifier *string
	tags           *Refs
	branches       *Refs
	branchesURL    string
	tagsURL        string
	homeURL        string
	website        any
	cloneHTTPSURL  string
	vcsType        any
	repoData       *phpjson.Array
	fallbackDriver *GitDriver
}

var (
	// The URL pattern is case-insensitive in Composer; letters are spelled out so Go's folding of
	// K (U+212A) does not widen it.
	bitbucketURL  = lazyregexp.New(`^[hH][tT][tT][pP][sS]?://[bB][iI][tT][bB][uU][cC][kK][eE][tT]\.[oO][rR][gG]/([^/]+)/([^/]+?)(?:\.[gG][iI][tT]|/?)?\n?$`)
	cloneUserinfo = lazyregexp.New(`https://([^@]+@)?`)
)

// NewBitbucketDriver configures a Bitbucket driver for repoConfig's url.
func NewBitbucketDriver(_ context.Context, env *Env, repoConfig *phpjson.Array) *BitbucketDriver {
	d := &BitbucketDriver{base: newBase(env, repoConfig)}
	d.self = d
	return d
}

// Initialize reads the owner and name from the URL; the API is first read for the root identifier.
func (d *BitbucketDriver) Initialize(context.Context) error {
	m := bitbucketURL.FindStringSubmatch(d.url)
	if m == nil {
		return &ArgumentError{"The Bitbucket repository URL " + transport.Sanitize(d.url) + " is invalid. It must be the HTTPS URL of a Bitbucket repository."}
	}
	d.owner, d.repository = m[1], m[2]
	d.originURL = "bitbucket.org"
	repoDir, err := d.env.Config.Get("cache-repo-dir", 0)
	if err != nil {
		return err
	}
	readOnly, _ := d.env.Config.Get("cache-read-only", 0)
	d.cache = cache.New(d.env.IO, strings.Join([]string{phpjson.ToString(repoDir), d.originURL, d.owner, d.repository}, "/"), cache.DefaultAllowlist, phpjson.Truthy(readOnly))
	return nil
}

// URL is the repository's https clone URL without credentials.
func (d *BitbucketDriver) URL() string {
	if d.fallbackDriver != nil {
		return d.fallbackDriver.URL()
	}
	return d.cloneHTTPSURL
}

func (d *BitbucketDriver) apiURL() string {
	return "https://api.bitbucket.org/2.0/repositories/" + d.owner + "/" + d.repository
}

// fetchRepoData reads the repository's links and settings; false means the git fallback took over.
func (d *BitbucketDriver) fetchRepoData(ctx context.Context) (bool, error) {
	resp, err := d.contents(ctx, d.apiURL()+"?fields=-project%2C-owner", true)
	if err != nil {
		return false, err
	}
	data, err := resp.DecodeJSON()
	if err != nil {
		return false, err
	}
	if d.fallbackDriver != nil {
		return false, nil
	}
	repoData, _ := data.(*phpjson.Array)
	clones, _ := phpjson.Path(repoData, "links", "clone").(*phpjson.Array)
	for _, link := range clones.Values() {
		link, _ := link.(*phpjson.Array)
		if link.Value("name") == "https" {
			d.cloneHTTPSURL = cloneUserinfo.ReplaceAllString(phpjson.ToString(link.Value("href")), "https://")
		}
	}
	d.hasIssues = phpjson.Truthy(repoData.Value("has_issues"))
	d.branchesURL = phpjson.ToString(phpjson.Path(repoData, "links", "branches", "href"))
	d.tagsURL = phpjson.ToString(phpjson.Path(repoData, "links", "tags", "href"))
	d.homeURL = phpjson.ToString(phpjson.Path(repoData, "links", "html", "href"))
	d.website = repoData.Value("website")
	d.vcsType = repoData.Value("scm")
	d.repoData = repoData
	return true, nil
}

// ComposerInformation is the composer.json at identifier with the support and homepage data
// Bitbucket knows about filled in.
func (d *BitbucketDriver) ComposerInformation(ctx context.Context, identifier string) (*phpjson.Array, error) {
	if d.fallbackDriver != nil {
		return d.fallbackDriver.ComposerInformation(ctx, identifier)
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
	repoURL := "https://" + d.originURL + "/" + d.owner + "/" + d.repository
	if !supportArray.Isset("source") {
		source, err := d.sourceURL(ctx, repoURL, identifier)
		if err != nil {
			return nil, err
		}
		setSupport("source", source)
	}
	if !supportArray.Isset("issues") && d.hasIssues {
		setSupport("issues", repoURL+"/issues")
	}
	if !composer.Isset("homepage") {
		if phpjson.Truthy(d.website) {
			composer.SetString("homepage", d.website)
		} else {
			composer.SetString("homepage", d.homeURL)
		}
	}
	d.infoCache[identifier] = composer
	return composer, nil
}

// sourceURL links to the tree at identifier, by the tag or branch naming it when there is one.
func (d *BitbucketDriver) sourceURL(ctx context.Context, repoURL, identifier string) (string, error) {
	tags, err := d.Tags(ctx)
	if err != nil {
		return "", err
	}
	branches, err := d.Branches(ctx)
	if err != nil {
		return "", err
	}
	label := identifier
	for _, refs := range []*Refs{tags, branches} {
		if name, ok := firstRefTo(refs, identifier); ok {
			label = name
			break
		}
	}
	for _, refs := range []*Refs{tags, branches} {
		if hash, ok := refs.Get(label); ok {
			return repoURL + "/src/" + hash + "/?at=" + label, nil
		}
	}
	return repoURL + "/src", nil
}

// firstRefTo is array_search(...) ?: for refs: the first name pointing at id, unless that name is
// falsy in PHP.
func firstRefTo(refs *Refs, id string) (string, bool) {
	for _, name := range refs.Names() {
		if target, _ := refs.Get(name); target == id {
			return name, phpjson.Truthy(name)
		}
	}
	return "", false
}

// branchCommit resolves a branch name with a slash to its commit, as the API cannot take those.
func (d *BitbucketDriver) branchCommit(ctx context.Context, identifier string) (string, error) {
	if !strings.Contains(identifier, "/") {
		return identifier, nil
	}
	branches, err := d.Branches(ctx)
	if err != nil {
		return "", err
	}
	if id, ok := branches.Get(identifier); ok {
		return id, nil
	}
	return identifier, nil
}

// FileContent reads file at identifier through the src API.
func (d *BitbucketDriver) FileContent(ctx context.Context, file, identifier string) (*string, error) {
	if d.fallbackDriver != nil {
		return d.fallbackDriver.FileContent(ctx, file, identifier)
	}
	identifier, err := d.branchCommit(ctx, identifier)
	if err != nil {
		return nil, err
	}
	resp, err := d.contents(ctx, d.apiURL()+"/src/"+identifier+"/"+file, false)
	if err != nil {
		return nil, err
	}
	content := string(resp.Body)
	return &content, nil
}

// ChangeDate is the commit date of identifier.
func (d *BitbucketDriver) ChangeDate(ctx context.Context, identifier string) (*time.Time, error) {
	if d.fallbackDriver != nil {
		return d.fallbackDriver.ChangeDate(ctx, identifier)
	}
	identifier, err := d.branchCommit(ctx, identifier)
	if err != nil {
		return nil, err
	}
	resp, err := d.contents(ctx, d.apiURL()+"/commit/"+identifier+"?fields=date", false)
	if err != nil {
		return nil, err
	}
	data, err := resp.DecodeJSON()
	if err != nil {
		return nil, err
	}
	commit, _ := data.(*phpjson.Array)
	raw := phpjson.ToString(commit.Value("date"))
	date, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, &RuntimeError{"DateTimeImmutable::__construct(): Failed to parse time string (" + raw + ")"}
	}
	return &date, nil
}

// Source is the clone URL at identifier.
func (d *BitbucketDriver) Source(identifier string) *phpjson.Array {
	if d.fallbackDriver != nil {
		return d.fallbackDriver.Source(identifier)
	}
	source := phpjson.NewArray()
	source.SetString("type", d.vcsType)
	source.SetString("url", d.URL())
	source.SetString("reference", identifier)
	return source
}

// Dist is Bitbucket's zip download of identifier.
func (d *BitbucketDriver) Dist(ctx context.Context, identifier string) (*phpjson.Array, error) {
	if d.fallbackDriver != nil {
		return d.fallbackDriver.Dist(ctx, identifier)
	}
	dist := phpjson.NewArray()
	dist.SetString("type", "zip")
	dist.SetString("url", "https://bitbucket.org/"+d.owner+"/"+d.repository+"/get/"+identifier+".zip")
	dist.SetString("reference", identifier)
	dist.SetString("shasum", "")
	return dist, nil
}

// Tags lists the tags, newest first, following the API's next links.
func (d *BitbucketDriver) Tags(ctx context.Context) (*Refs, error) {
	if d.fallbackDriver != nil {
		return d.fallbackDriver.Tags(ctx)
	}
	if d.tags == nil {
		tags, err := d.refs(ctx, d.tagsURL+"?pagelen=100&fields=values.name%2Cvalues.target.hash%2Cnext&sort=-target.date")
		if err != nil {
			return nil, err
		}
		d.tags = tags
	}
	return d.tags, nil
}

// Branches lists the branches, newest first, following the API's next links.
func (d *BitbucketDriver) Branches(ctx context.Context) (*Refs, error) {
	if d.fallbackDriver != nil {
		return d.fallbackDriver.Branches(ctx)
	}
	if d.branches == nil {
		branches, err := d.refs(ctx, d.branchesURL+"?pagelen=100&fields=values.name%2Cvalues.target.hash%2Cvalues.heads%2Cnext&sort=-target.date")
		if err != nil {
			return nil, err
		}
		d.branches = branches
	}
	return d.branches, nil
}

func (d *BitbucketDriver) refs(ctx context.Context, resource string) (*Refs, error) {
	refs := &Refs{}
	for {
		resp, err := d.contents(ctx, resource, false)
		if err != nil {
			return nil, err
		}
		data, err := resp.DecodeJSON()
		if err != nil {
			return nil, err
		}
		page, _ := data.(*phpjson.Array)
		values, _ := page.Value("values").(*phpjson.Array)
		for _, value := range values.Values() {
			value, _ := value.(*phpjson.Array)
			refs.Set(phpjson.ToString(value.Value("name")), phpjson.ToString(phpjson.Path(value, "target", "hash")))
		}
		next := page.Value("next")
		if !phpjson.Truthy(next) {
			return refs, nil
		}
		resource = phpjson.ToString(next)
	}
}

// contents fetches an API URL, retrying with the bitbucket.accesstoken git config or falling back to
// git when Bitbucket refuses.
func (d *BitbucketDriver) contents(ctx context.Context, rawURL string, fetchingRepoData bool) (*transport.Response, error) {
	resp, err := d.base.contents(ctx, rawURL)
	failure := (*transport.TransportError)(nil)
	if !errors.As(err, &failure) {
		return resp, err
	}
	refused := failure.StatusCode == 403 || failure.StatusCode == 404 ||
		failure.StatusCode == 401 && strings.HasPrefix(failure.Message, "Could not authenticate against")
	if !refused {
		return nil, err
	}
	auth := d.env.auth()
	if !auth.Has(d.originURL) && auth.BitbucketOAuth(ctx, d.originURL) {
		return d.base.contents(ctx, rawURL)
	}
	if !auth.Interactive() && fetchingRepoData {
		if err := d.attemptCloneFallback(ctx); err != nil {
			return nil, err
		}
		dummy := dummyResponse
		return &dummy, nil
	}
	return nil, err
}

func (d *BitbucketDriver) sshURL() string {
	return "git@ssh." + d.originURL + ":" + d.owner + "/" + d.repository + ".git"
}

func (d *BitbucketDriver) attemptCloneFallback(ctx context.Context) error {
	if d.repoConfig.Value("allow-git-fallback") == false {
		return &RuntimeError{"Fallback to git driver disabled"}
	}
	driver := NewGitDriver(ctx, d.env, phpjson.Pair("url", d.sshURL()))
	if err := driver.Initialize(ctx); err != nil {
		ui.Report(d.env.IO, ui.Normal, ui.Failure("<error>Failed to clone the "+d.sshURL()+" repository, try running in interactive mode so that you can enter your Bitbucket OAuth consumer credentials</error>",
			"Can't clone "+ui.Escape(d.sshURL()), "Pico needs a Bitbucket OAuth consumer to read it. Run the command again in an interactive terminal to enter one."))
		return err
	}
	d.fallbackDriver = driver
	return nil
}

// RootIdentifier is the repository's main branch, read with the repository data.
func (d *BitbucketDriver) RootIdentifier(ctx context.Context) (string, error) {
	if d.fallbackDriver != nil {
		return d.fallbackDriver.RootIdentifier(ctx)
	}
	if d.rootIdentifier != nil {
		return *d.rootIdentifier, nil
	}
	ok, err := d.fetchRepoData(ctx)
	if err != nil {
		return "", err
	}
	if !ok {
		return d.fallbackDriver.RootIdentifier(ctx)
	}
	if d.vcsType != "git" {
		return "", &RuntimeError{transport.Sanitize(d.url) + " does not appear to be a git repository, use " + d.cloneHTTPSURL +
			" but remember that Bitbucket no longer supports the mercurial repositories. https://bitbucket.org/blog/sunsetting-mercurial-support-in-bitbucket"}
	}
	root := "master"
	if name := phpjson.Path(d.repoData, "mainbranch", "name"); name != nil {
		root = phpjson.ToString(name)
	}
	d.rootIdentifier = &root
	return root, nil
}

// SupportsBitbucket is GitBitbucketDriver::supports: an http(s) bitbucket.org repository URL.
func SupportsBitbucket(_ context.Context, _ *Env, rawURL string, _ bool) (bool, error) {
	return bitbucketURL.MatchString(rawURL), nil
}
