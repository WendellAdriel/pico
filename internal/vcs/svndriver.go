package vcs

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/cache"
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/transport"
)

// SvnDriver reads a Subversion repository with a trunk, branches and tags layout.
type SvnDriver struct {
	base
	baseURL        string
	tags           *Refs
	branches       *Refs
	rootIdentifier string

	trunkPath, branchesPath, tagsPath string
	// noTrunk, noBranches and noTags are a path set to false: the layout has no such folder.
	noTrunk, noBranches, noTags bool
	packagePath                 string
	cacheCredentials            bool
	util                        *Svn
}

var (
	svnRevision   = lazyregexp.New(`@\d+$`)
	svnIdentifier = lazyregexp.New(`^(.+?)(@\d+)?/$`)
	svnListing    = lazyregexp.New(`^\s*(\S+).*?(\S+)\s*$`)
	svnChangeDate = lazyregexp.New(`^Last Changed Date: ([^(]+)`)
)

// NewSvnDriver configures an svn driver for repoConfig's url.
func NewSvnDriver(_ context.Context, env *Env, repoConfig *phpjson.Array) *SvnDriver {
	d := &SvnDriver{base: newBase(env, repoConfig), trunkPath: "trunk", branchesPath: "branches", tagsPath: "tags", cacheCredentials: true}
	d.self = d
	return d
}

// svnNormalizeURL is normalizeUrl: an absolute path becomes a file:// URL.
func svnNormalizeURL(url string) string {
	if strings.HasPrefix(url, "/") || len(url) > 1 && url[1] == ':' || strings.HasPrefix(url, `\\`) {
		return "file://" + strings.ReplaceAll(url, `\`, "/")
	}
	return url
}

// layoutPath reads a trunk-path, branches-path or tags-path setting; false means none.
func (d *SvnDriver) layoutPath(key string, path *string, none *bool) {
	value, ok := d.repoConfig.GetString(key)
	if !ok || value == nil {
		return
	}
	if value == false {
		*path, *none = "", true
		return
	}
	*path = phpjson.ToString(value)
}

// Initialize reads the layout settings and lists the branches and tags.
func (d *SvnDriver) Initialize(ctx context.Context) error {
	d.url = strings.TrimRight(svnNormalizeURL(d.url), "/")
	d.baseURL = d.url
	d.layoutPath("trunk-path", &d.trunkPath, &d.noTrunk)
	d.layoutPath("branches-path", &d.branchesPath, &d.noBranches)
	d.layoutPath("tags-path", &d.tagsPath, &d.noTags)
	if value, ok := d.repoConfig.GetString("svn-cache-credentials"); ok {
		d.cacheCredentials = phpjson.Truthy(value)
	}
	if value, ok := d.repoConfig.GetString("package-path"); ok && value != nil {
		d.packagePath = "/" + strings.Trim(phpjson.ToString(value), "/")
	}
	if pos := strings.LastIndex(d.url, "/"+d.trunkPath); pos >= 0 {
		d.baseURL = d.url[:pos]
	}
	repoDir, err := d.env.Config.Get("cache-repo-dir", 0)
	if err != nil {
		return err
	}
	readOnly, _ := d.env.Config.Get("cache-read-only", 0)
	d.cache = cache.New(d.env.IO, phpjson.ToString(repoDir)+"/"+cache.DirName(transport.Sanitize(d.baseURL)), cache.DefaultAllowlist, phpjson.Truthy(readOnly))
	if _, err := d.Branches(ctx); err != nil {
		return err
	}
	_, err = d.Tags(ctx)
	return err
}

// RootIdentifier is trunk's identifier, or the trunk path when trunk was not listed.
func (d *SvnDriver) RootIdentifier(context.Context) (string, error) {
	if d.rootIdentifier != "" {
		return d.rootIdentifier, nil
	}
	return d.trunkPath, nil
}

// Source is the svn source at identifier, relative to the repository root.
func (d *SvnDriver) Source(identifier string) *phpjson.Array {
	source := phpjson.NewArray()
	source.SetString("type", "svn")
	source.SetString("url", d.baseURL)
	source.SetString("reference", identifier)
	return source
}

// Dist is none: svn repositories install from source.
func (d *SvnDriver) Dist(context.Context, string) (*phpjson.Array, error) { return nil, nil }

// ComposerInformation reads composer.json at identifier, cached by revision; a path svn reports as
// missing counts as no composer.json.
func (d *SvnDriver) ComposerInformation(ctx context.Context, identifier string) (*phpjson.Array, error) {
	if info, ok := d.infoCache[identifier]; ok {
		return info, nil
	}
	cacheable := d.cache != nil && svnRevision.MatchString(identifier)
	if cacheable {
		if res, ok := d.cache.Read(identifier + ".json"); ok && phpjson.Truthy(string(res)) {
			if string(res) == `""` {
				res = []byte("null")
				d.cache.Write(identifier+".json", res)
			}
			parsed, err := jsonfile.ParseJSON(string(res), "")
			if err != nil {
				return nil, err
			}
			info, _ := parsed.(*phpjson.Array)
			d.infoCache[identifier] = info
			return info, nil
		}
	}
	info, err := d.baseComposerInformation(ctx, identifier)
	if err != nil {
		var transportErr *transport.TransportError
		message := strings.ToLower(err.Error())
		if !errors.As(err, &transportErr) || !strings.Contains(message, "path not found") && !strings.Contains(message, "svn: warning: w160013") {
			return nil, err
		}
		info = nil
	}
	if cacheable {
		encoded := "null"
		if info != nil {
			encoded = phpjson.MustEncode(info, phpjson.UnescapedUnicode|phpjson.UnescapedSlashes)
		}
		d.cache.Write(identifier+".json", []byte(encoded))
	}
	d.infoCache[identifier] = info
	return info, nil
}

// splitIdentifier is the path and @revision of an identifier such as /tags/1.0/@12.
func splitIdentifier(identifier string) (path, rev string) {
	identifier = "/" + strings.Trim(identifier, "/") + "/"
	if m := svnIdentifier.FindStringSubmatch(identifier); m != nil && m[2] != "" {
		return m[1], m[2]
	}
	return identifier, ""
}

// FileContent is svn cat of file at identifier, nil when empty. Failures are transport errors.
func (d *SvnDriver) FileContent(ctx context.Context, file, identifier string) (*string, error) {
	path, rev := splitIdentifier(identifier)
	output, err := d.execute(ctx, []string{"svn", "cat"}, d.baseURL+path+file+rev)
	if err != nil {
		return nil, &transport.TransportError{Message: err.Error()}
	}
	if strings.Trim(output, phpjson.TrimSet) == "" {
		return nil, nil
	}
	return &output, nil
}

// ChangeDate is svn info's Last Changed Date at identifier.
func (d *SvnDriver) ChangeDate(ctx context.Context, identifier string) (*time.Time, error) {
	path, rev := splitIdentifier(identifier)
	output, err := d.execute(ctx, []string{"svn", "info"}, d.baseURL+path+rev)
	if err != nil {
		return nil, err
	}
	for _, line := range gitutil.SplitLines(output) {
		if m := svnChangeDate.FindStringSubmatch(line); m != nil {
			date, err := time.Parse("2006-01-02 15:04:05 -0700", strings.TrimSpace(m[1]))
			if err != nil {
				return nil, &RuntimeError{"DateTimeImmutable::__construct(): Failed to parse time string (" + m[1] + ")"}
			}
			return &date, nil
		}
	}
	return nil, nil
}

// list reads svn ls --verbose of folder: the folder's own revision ("./") and its entries.
func (d *SvnDriver) list(ctx context.Context, url string, each func(rev int, name string) bool) error {
	output, err := d.execute(ctx, []string{"svn", "ls", "--verbose"}, url)
	if err != nil || output == "" {
		return err
	}
	for _, line := range gitutil.SplitLines(output) {
		line = strings.Trim(line, phpjson.TrimSet)
		if m := svnListing.FindStringSubmatch(line); line != "" && m != nil {
			if !each(phpInt(m[1]), m[2]) {
				break
			}
		}
	}
	return nil
}

// phpInt is PHP's (int) cast of a string: its leading digits.
func phpInt(s string) int {
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	n, _ := strconv.Atoi(s[:end])
	return n
}

// Tags lists the folders under the tags path, each at the newest of its and the folder's revision.
func (d *SvnDriver) Tags(ctx context.Context) (*Refs, error) {
	if d.tags != nil {
		return d.tags, nil
	}
	tags := &Refs{}
	if !d.noTags {
		if err := d.listFolders(ctx, d.tagsPath, tags); err != nil {
			return nil, err
		}
	}
	d.tags = tags
	return tags, nil
}

func (d *SvnDriver) listFolders(ctx context.Context, folder string, refs *Refs) error {
	lastRev := 0
	return d.list(ctx, d.baseURL+"/"+folder, func(rev int, name string) bool {
		if name == "./" {
			lastRev = rev
		} else {
			refs.Set(strings.TrimRight(name, "/"), d.buildIdentifier("/"+folder+"/"+name, max(lastRev, rev)))
		}
		return true
	})
}

// Branches lists trunk and the folders under the branches path.
func (d *SvnDriver) Branches(ctx context.Context) (*Refs, error) {
	if d.branches != nil {
		return d.branches, nil
	}
	branches := &Refs{}
	trunkParent := d.baseURL + "/" + d.trunkPath
	if d.noTrunk {
		trunkParent = d.baseURL + "/"
	}
	err := d.list(ctx, trunkParent, func(rev int, name string) bool {
		if name != "./" {
			return true
		}
		branches.Set("trunk", d.buildIdentifier("/"+d.trunkPath, rev))
		d.rootIdentifier, _ = branches.Get("trunk")
		return false
	})
	if err != nil {
		return nil, err
	}
	if !d.noBranches {
		if err := d.listFolders(ctx, d.branchesPath, branches); err != nil {
			return nil, err
		}
	}
	d.branches = branches
	return branches, nil
}

// execute runs an svn command, naming the repository when it fails.
func (d *SvnDriver) execute(ctx context.Context, command []string, url string) (string, error) {
	if d.util == nil {
		d.util = NewSvn(d.env, d.baseURL)
		d.util.SetCacheCredentials(d.cacheCredentials)
	}
	output, err := d.util.Execute(ctx, command, url, "", "", false)
	if err == nil {
		return output, nil
	}
	if d.util.BinaryVersion(ctx) == "" {
		return "", &MissingToolError{Tool: "svn", Message: "Failed to load " + transport.Sanitize(d.url) + ", svn was not found, check that it is installed and in your PATH env.\n\n" + d.util.errs}
	}
	return "", &RuntimeError{"Repository " + transport.Sanitize(d.url) + " could not be processed, " + transport.Sanitize(err.Error())}
}

// buildIdentifier is the path to trunk, a branch or a tag with package-path and the revision.
func (d *SvnDriver) buildIdentifier(baseDir string, revision int) string {
	return strings.TrimRight(baseDir, "/") + d.packagePath + "/@" + strconv.Itoa(revision)
}

// SupportsSvn is SvnDriver::supports: an svn URL, or one svn info accepts or asks credentials for.
func SupportsSvn(ctx context.Context, env *Env, url string, deep bool) (bool, error) {
	url = svnNormalizeURL(url)
	if matchFold(svnURL, url) {
		return true, nil
	}
	if !deep && !IsLocalPath(url) {
		return false, nil
	}
	stderr, ok := probe(ctx, env, "", "svn", "info", "--non-interactive", "--", url)
	return ok || matchFold(svnAuthFailure, stderr), nil
}
