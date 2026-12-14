package repository

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/vcs"
	"github.com/WendellAdriel/pico/internal/version"
)

// DriverType is one entry of VcsRepository's driver list: how to build a driver and whether it
// handles a URL.
type DriverType struct {
	Name string
	// Class groups types that share one Composer driver class; a repository names its driver by the
	// first type of the class. Empty means the class is the type's own.
	Class    string
	New      func(ctx context.Context, env *vcs.Env, repoConfig *phpjson.Array) vcs.Driver
	Supports func(ctx context.Context, env *vcs.Env, url string, deep bool) (bool, error)
}

// DriverTypes is Composer's driver order; svn comes last as no check identifies it for sure.
var DriverTypes = []DriverType{
	{Name: "github", New: func(ctx context.Context, env *vcs.Env, c *phpjson.Array) vcs.Driver {
		return vcs.NewGitHubDriver(ctx, env, c)
	}, Supports: vcs.SupportsGitHub},
	{Name: "gitlab", New: func(ctx context.Context, env *vcs.Env, c *phpjson.Array) vcs.Driver {
		return vcs.NewGitLabDriver(ctx, env, c)
	}, Supports: vcs.SupportsGitLab},
	{Name: "bitbucket", New: newBitbucket, Supports: vcs.SupportsBitbucket},
	{Name: "git-bitbucket", Class: "bitbucket", New: newBitbucket, Supports: vcs.SupportsBitbucket},
	{Name: "forgejo", New: func(ctx context.Context, env *vcs.Env, c *phpjson.Array) vcs.Driver {
		return vcs.NewForgejoDriver(ctx, env, c)
	}, Supports: vcs.SupportsForgejo},
	{Name: "git", New: func(ctx context.Context, env *vcs.Env, c *phpjson.Array) vcs.Driver {
		return vcs.NewGitDriver(ctx, env, c)
	}, Supports: vcs.SupportsGit},
	{Name: "hg", New: func(ctx context.Context, env *vcs.Env, c *phpjson.Array) vcs.Driver {
		return vcs.NewHgDriver(ctx, env, c)
	}, Supports: vcs.SupportsHg},
	{Name: "perforce", New: func(ctx context.Context, env *vcs.Env, c *phpjson.Array) vcs.Driver {
		return vcs.NewPerforceDriver(ctx, env, c)
	}, Supports: vcs.SupportsPerforce},
	{Name: "fossil", New: func(ctx context.Context, env *vcs.Env, c *phpjson.Array) vcs.Driver {
		return vcs.NewFossilDriver(ctx, env, c)
	}, Supports: vcs.SupportsFossil},
	{Name: "svn", New: func(ctx context.Context, env *vcs.Env, c *phpjson.Array) vcs.Driver {
		return vcs.NewSvnDriver(ctx, env, c)
	}, Supports: vcs.SupportsSvn},
}

func newBitbucket(ctx context.Context, env *vcs.Env, c *phpjson.Array) vcs.Driver {
	return vcs.NewBitbucketDriver(ctx, env, c)
}

// VCS is VcsRepository: the package versions of a repository's tags and branches.
type VCS struct {
	Array

	ctx        context.Context
	env        *vcs.Env
	url        string
	typ        string
	repoConfig *phpjson.Array
	drivers    []DriverType

	driver      vcs.Driver
	driverName  string
	packageName string
	only        *regexp.Regexp
	exclude     *regexp.Regexp
	// RootRequiredBranches holds the normalized branch versions the root package requires, by lowercased
	// package name; only-branches keeps them (ed09552b2).
	RootRequiredBranches map[string][]string

	// BranchErrorOccurred reports a branch whose composer.json could not be loaded.
	BranchErrorOccurred bool
	// EmptyReferences lists the refs without a composer.json.
	EmptyReferences []string
	// TransportErrors holds the transport failures per "tags" or "branches" and ref name.
	TransportErrors map[string]map[string]error
}

// NewVCS configures a VCS repository. Its url expands ~ and variables from env.Environ.
func NewVCS(ctx context.Context, repoConfig *phpjson.Array, env *vcs.Env, drivers []DriverType) (*VCS, error) {
	expand := composerconfig.Env(func(name string) (string, bool) { return gitutil.LookupEnv(env.Environ, name) })
	url, err := expand.ExpandPath(phpjson.ToString(repoConfig.Value("url")))
	if err != nil {
		return nil, err
	}
	repoConfig = repoConfig.Clone()
	repoConfig.SetString("url", url)
	typ := "vcs"
	if t := repoConfig.Value("type"); t != nil {
		typ = phpjson.ToString(t)
	}
	if drivers == nil {
		drivers = DriverTypes
	}
	r := &VCS{ctx: ctx, env: env, url: url, typ: typ, repoConfig: repoConfig, drivers: drivers, TransportErrors: map[string]map[string]error{}}
	if r.only, err = r.branchFilter("only-branches"); err != nil {
		return nil, err
	}
	if r.exclude, err = r.branchFilter("exclude-branches"); err != nil {
		return nil, err
	}
	r.owner, r.load = r, r.initialize
	return r, nil
}

// branchFilter is createBranchFilterRegex: case-sensitive branch name patterns.
func (r *VCS) branchFilter(key string) (*regexp.Regexp, error) {
	value := r.repoConfig.Value(key)
	if value == nil {
		return nil, nil
	}
	list, ok := value.(*phpjson.Array)
	var names []string
	if ok {
		for _, v := range list.Values() {
			name, isString := v.(string)
			if !isString {
				ok = false
				break
			}
			names = append(names, name)
		}
	}
	if !ok {
		return nil, &ArgumentError{`"` + key + `" key for repository ` + transport.Sanitize(r.url) + " should be an array of strings"}
	}
	if key == "exclude-branches" && len(names) == 0 {
		return nil, nil
	}
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = strings.ReplaceAll(regexp.QuoteMeta(name), `\*`, `.*`)
	}
	return regexp.MustCompile(`^(?:` + strings.Join(quoted, "|") + `)$`), nil
}

// Name is "vcs repo (<driver type> <url>)".
func (r *VCS) Name() string {
	name := r.typ
	if _, err := r.Driver(); err == nil && r.driverName != "" {
		name = r.driverName
	}
	return "vcs repo (" + name + " " + transport.Sanitize(r.url) + ")"
}

// Config is the repository's configuration.
func (r *VCS) Config() *phpjson.Array { return r.repoConfig }

// Driver is getDriver: the driver of the configured type, or the first that supports the URL,
// asking each driver again with a deep check when none matches. It is nil when none does.
func (r *VCS) Driver() (vcs.Driver, error) {
	if r.driver != nil {
		return r.driver, nil
	}
	start := func(t DriverType) (vcs.Driver, error) {
		driver := t.New(r.ctx, r.env, r.repoConfig)
		if err := driver.Initialize(r.ctx); err != nil {
			return nil, err
		}
		r.driver, r.driverName = driver, r.className(t)
		return driver, nil
	}
	for _, t := range r.drivers {
		if t.Name == r.typ {
			return start(t)
		}
	}
	for _, deep := range []bool{false, true} {
		for _, t := range r.drivers {
			if t.Supports == nil {
				continue
			}
			ok, err := t.Supports(r.ctx, r.env, r.url, deep)
			if err != nil {
				return nil, err
			}
			if ok {
				return start(t)
			}
		}
	}
	return nil, nil
}

// className is the first driver type that shares t's class.
func (r *VCS) className(t DriverType) string {
	class := func(t DriverType) string {
		if t.Class != "" {
			return t.Class
		}
		return t.Name
	}
	for _, other := range r.drivers {
		if class(other) == class(t) {
			return other.Name
		}
	}
	return t.Name
}

func (r *VCS) veryVerbose(message string) { r.env.IO.WriteErrorAt(ui.VeryVerbose, message) }

// skipped reports a tag or branch left out of the repository, a detail for -vv.
func (r *VCS) skipped(n ui.Notice) { ui.Report(r.env.IO, ui.VeryVerbose, n) }

// verbosity is the terminal's output level; an IO that cannot tell counts as normal.
func verbosity(io transport.IO) ui.Verbosity {
	if terminal, ok := io.(transport.TerminalIO); ok {
		return terminal.Verbosity
	}
	return ui.Normal
}

var (
	tagDevSuffix  = lazyregexp.New(`(?i)[.-]?dev$`)
	devAffix      = lazyregexp.New(`(?i)(^dev-|[.-]?dev$)`)
	sevenNines    = lazyregexp.New(`(\.9{7})+`)
	releasePrefix = "release-"
)

// shouldRethrow reports transport failures that end loading: auth, rate limits and server errors.
func shouldRethrow(err error) bool {
	code := transport.StatusCode(err)
	return code == 401 || code == 403 || code == 429 || code >= 500
}

func isTransport(err error) bool {
	var transportErr *transport.TransportError
	return errors.As(err, &transportErr)
}

func isRepositorySecurityError(err error) bool {
	var security *SecurityError
	return errors.As(err, &security)
}

func (r *VCS) initialize() error {
	driver, err := r.Driver()
	if err != nil {
		return err
	}
	if driver == nil {
		return &ArgumentError{"No driver found to handle VCS repository " + transport.Sanitize(r.url)}
	}
	ctx := r.ctx
	loader := packages.Loader{}
	hasRootComposer := false
	root, err := driver.RootIdentifier(ctx)
	if err == nil {
		hasRootComposer, err = driver.HasComposerFile(ctx, root)
	}
	if err == nil && hasRootComposer {
		var data *phpjson.Array
		if data, err = driver.ComposerInformation(ctx, root); err == nil && phpjson.Truthy(data.Value("name")) {
			r.packageName = phpjson.ToString(data.Value("name"))
		}
	}
	if err != nil {
		if isRepositorySecurityError(err) || isTransport(err) && shouldRethrow(err) {
			return err
		}
		if verbosity(r.env.IO) >= ui.VeryVerbose {
			// Composer asks the driver again for the message, which fails the same way when the
			// root identifier was the problem.
			root, rootErr := driver.RootIdentifier(ctx)
			if rootErr != nil {
				return rootErr
			}
			r.skipped(ui.Failure("<error>Skipped parsing "+root+", "+err.Error()+"</error>", ui.Escape("Skipped "+root), ui.Escape(err.Error())))
		}
	}
	label := func() string {
		if r.packageName != "" {
			return r.packageName
		}
		return transport.Sanitize(r.url)
	}

	tags, err := driver.Tags(ctx)
	if err != nil {
		return err
	}
	for _, name := range tags.Names() {
		identifier, _ := tags.Get(name)
		message := "Reading composer.json of <info>" + label() + "</info> (<comment>" + ui.Escape(name) + "</comment>)"
		tag := strings.ReplaceAll(name, releasePrefix, "")
		parsedTag, err := version.Normalize(tag)
		if err != nil {
			r.skipped(ui.Warning("<warning>Skipped tag "+ui.Escape(tag)+", invalid tag name</warning>", ui.Escape("Skipped tag "+tag), "Its name isn't a version."))
			continue
		}
		r.env.IO.WriteErrorAt(ui.Verbose, message)
		if err := r.loadTag(driver, &loader, tag, parsedTag, identifier); err != nil {
			if isRepositorySecurityError(err) {
				return err
			}
			if isTransport(err) {
				if err := r.skipUnreadable("tags", "tag", tag, identifier, err); err != nil {
					return err
				}
				continue
			}
			r.skipped(ui.Warning("<warning>Skipped tag "+ui.Escape(tag)+", "+err.Error()+"</warning>", ui.Escape("Skipped tag "+tag), ui.Escape(err.Error())))
		}
	}

	branches, err := driver.Branches(ctx)
	if err != nil {
		return err
	}
	if root, err = driver.RootIdentifier(ctx); err != nil {
		return err
	}
	ordered := &vcs.Refs{}
	if id, ok := branches.Get(root); hasRootComposer && ok {
		ordered.Set(root, id)
	}
	for _, name := range branches.Names() {
		if _, ok := ordered.Get(name); !ok {
			id, _ := branches.Get(name)
			ordered.Set(name, id)
		}
	}
	for _, name := range r.filterBranches(ordered, root) {
		identifier, _ := ordered.Get(name)
		r.env.IO.WriteErrorAt(ui.Verbose, "Reading composer.json of <info>"+label()+"</info> (<comment>"+ui.Escape(name)+"</comment>)")
		parsedBranch := version.NormalizeBranch(name)
		if _, err := version.ParseConstraints(parsedBranch); err != nil {
			r.skipped(ui.Warning("<warning>Skipped branch "+ui.Escape(name)+", invalid name</warning>", ui.Escape("Skipped branch "+name), "Its name isn't valid."))
			continue
		}
		var prettyVersion string
		if strings.HasPrefix(parsedBranch, "dev-") || parsedBranch == version.DefaultBranchAlias {
			prettyVersion = "dev-" + strings.ReplaceAll(name, "#", "+")
			parsedBranch = strings.ReplaceAll(parsedBranch, "#", "+")
		} else {
			prefix := ""
			if strings.HasPrefix(name, "v") {
				prefix = "v"
			}
			prettyVersion = prefix + sevenNines.ReplaceAllString(parsedBranch, ".x")
		}
		err := r.loadBranch(driver, &loader, name, prettyVersion, parsedBranch, identifier, root)
		if err == nil {
			continue
		}
		if isTransport(err) {
			if err := r.skipUnreadable("branches", "branch", name, identifier, err); err != nil {
				return err
			}
			continue
		}
		if isRepositorySecurityError(err) {
			return err
		}
		r.BranchErrorOccurred = true
		ui.Report(r.env.IO, ui.Normal, ui.Failure("\n<error>Skipped branch "+ui.Escape(name)+", "+err.Error()+"</error>\n",
			ui.Escape("Skipped branch "+name), ui.Escape(err.Error())))
	}
	driver.Cleanup()
	if len(r.packages) == 0 {
		return &InvalidError{"No valid composer.json was found in any branch or tag of " + transport.Sanitize(r.url) + ", could not load a package from it."}
	}
	return nil
}

// skipUnreadable handles a transport error reading a tag's or branch's composer.json: it records the
// error, remembers a 404's reference as empty, and skips the reference unless the error must stop the load.
func (r *VCS) skipUnreadable(kind, noun, name, identifier string, err error) error {
	r.transportError(kind, name, err)
	if transport.StatusCode(err) == 404 {
		r.EmptyReferences = append(r.EmptyReferences, identifier)
	}
	if shouldRethrow(err) {
		return err
	}
	status := strconv.Itoa(transport.StatusCode(err))
	r.skipped(ui.Warning("<warning>Skipped "+noun+" "+ui.Escape(name)+", no composer file was found ("+status+" HTTP status code)</warning>",
		ui.Escape("Skipped "+noun+" "+name), "It has no composer.json (HTTP "+status+")."))
	return nil
}

func (r *VCS) transportError(kind, name string, err error) {
	if r.TransportErrors[kind] == nil {
		r.TransportErrors[kind] = map[string]error{}
	}
	r.TransportErrors[kind][name] = err
}

func (r *VCS) loadTag(driver vcs.Driver, loader *packages.Loader, tag, parsedTag, identifier string) error {
	data, err := driver.ComposerInformation(r.ctx, identifier)
	if err != nil {
		return err
	}
	if data == nil {
		r.skipped(ui.Warning("<warning>Skipped tag "+ui.Escape(tag)+", no composer file</warning>", ui.Escape("Skipped tag "+tag), "It has no composer.json."))
		r.EmptyReferences = append(r.EmptyReferences, identifier)
		return nil
	}
	data = data.DeepClone()
	if v := data.Value("version"); v != nil {
		normalized, err := version.Normalize(phpjson.ToString(v))
		if err != nil {
			return err
		}
		data.SetString("version_normalized", normalized)
	} else {
		data.SetString("version", tag)
		data.SetString("version_normalized", parsedTag)
	}
	data.SetString("version", tagDevSuffix.ReplaceAllString(phpjson.ToString(data.Value("version")), ""))
	normalized := devAffix.ReplaceAllString(phpjson.ToString(data.Value("version_normalized")), "")
	data.SetString("version_normalized", normalized)
	data.DeleteString("default-branch")
	if normalized != parsedTag {
		if devAffix.MatchString(parsedTag) {
			r.skipped(ui.Warning("<warning>Skipped tag "+ui.Escape(tag)+", invalid tag name, tags can not use dev prefixes or suffixes</warning>", ui.Escape("Skipped tag "+tag), "Tags can't use dev prefixes or suffixes."))
		} else {
			r.skipped(ui.Warning("<warning>Skipped tag "+ui.Escape(tag)+", tag ("+parsedTag+") does not match version ("+normalized+") in composer.json</warning>",
				ui.Escape("Skipped tag "+tag), ui.Escape("It is "+parsedTag+", but its composer.json says "+normalized+".")))
		}
		return nil
	}
	name := r.packageName
	if name == "" {
		name = phpjson.ToString(data.Value("name"))
	}
	constraint, err := version.ParseConstraints(normalized)
	if err != nil {
		return err
	}
	if existing, err := r.FindPackage(name, constraint); err != nil {
		return err
	} else if existing != nil {
		r.skipped(ui.Warning("<warning>Skipped tag "+ui.Escape(tag)+", it conflicts with an another tag ("+existing.PrettyVersion()+") as both resolve to "+normalized+" internally</warning>",
			ui.Escape("Skipped tag "+tag), ui.Escape("Tag "+existing.PrettyVersion()+" is the same version ("+normalized+").")))
		return nil
	}
	r.veryVerbose("Importing tag " + tag + " (" + normalized + ")")
	processed, err := r.preProcess(driver, data, identifier)
	if err != nil {
		return err
	}
	pkg, err := loader.Load(processed, packages.KindComplete)
	if err != nil {
		return err
	}
	return r.AddPackage(pkg)
}

func (r *VCS) loadBranch(driver vcs.Driver, loader *packages.Loader, branch, prettyVersion, parsedBranch, identifier, root string) error {
	data, err := driver.ComposerInformation(r.ctx, identifier)
	if err != nil {
		return err
	}
	if data == nil {
		r.skipped(ui.Warning("<warning>Skipped branch "+ui.Escape(branch)+", no composer file</warning>", ui.Escape("Skipped branch "+branch), "It has no composer.json."))
		r.EmptyReferences = append(r.EmptyReferences, identifier)
		return nil
	}
	data = data.DeepClone()
	data.SetString("version", prettyVersion)
	data.SetString("version_normalized", parsedBranch)
	data.DeleteString("default-branch")
	if root == branch {
		data.SetString("default-branch", true)
	}
	r.veryVerbose("Importing branch " + branch + " (" + prettyVersion + ")")
	processed, err := r.preProcess(driver, data, identifier)
	if err != nil {
		return err
	}
	pkg, err := loader.Load(processed, packages.KindComplete)
	if err != nil {
		return err
	}
	return r.AddPackage(pkg)
}

// preProcess names every version after the default branch's package and fills in source and dist.
func (r *VCS) preProcess(driver vcs.Driver, data *phpjson.Array, identifier string) (*phpjson.Array, error) {
	if r.packageName != "" {
		data.SetString("name", r.packageName)
	} else {
		data.SetString("name", data.Value("name"))
	}
	data.DeleteString("published-time")
	if !data.Isset("dist") {
		dist, err := driver.Dist(r.ctx, identifier)
		if err != nil {
			return nil, err
		}
		if dist == nil {
			data.SetString("dist", nil)
		} else {
			data.SetString("dist", dist)
		}
	}
	if !data.Isset("source") {
		data.SetString("source", driver.Source(identifier))
	}
	dist, _ := data.Value("dist").(*phpjson.Array)
	if dist != nil && !dist.Isset("reference") {
		if reference := phpjson.Path(data, "source", "reference"); reference != nil {
			dist.SetString("reference", reference)
		}
	}
	return data, nil
}

// filterBranches applies only-branches and exclude-branches; the default branch always stays, and
// branches the root package requires pass only-branches.
func (r *VCS) filterBranches(branches *vcs.Refs, root string) []string {
	var kept []string
	for _, name := range branches.Names() {
		identifier, _ := branches.Get(name)
		if r.only == nil && r.exclude == nil || name == root || identifier == root {
			kept = append(kept, name)
			continue
		}
		reason := ""
		switch {
		case r.only != nil && !r.only.MatchString(name) && !r.requiredByRoot(name):
			reason = "not matching the only-branches filter"
		case r.exclude != nil && r.exclude.MatchString(name):
			reason = "matching the exclude-branches filter"
		default:
			kept = append(kept, name)
			continue
		}
		r.skipped(ui.Warning("<warning>Skipped branch "+ui.Escape(name)+", "+reason+"</warning>", ui.Escape("Skipped branch "+name), ui.Escape("Filtered out: "+reason+".")))
	}
	return kept
}

// requiredByRoot reports a branch the root package requires, matched as initialize loads its version,
// with # turned into +. Without a package name, which requirements apply is unknown.
func (r *VCS) requiredByRoot(branch string) bool {
	if r.packageName == "" {
		return false
	}
	return slices.Contains(r.RootRequiredBranches[strings.ToLower(r.packageName)], strings.ReplaceAll(version.NormalizeBranch(branch), "#", "+"))
}
