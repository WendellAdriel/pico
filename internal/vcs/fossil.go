package vcs

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/cache"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// fossil runs fossil commands and remembers the last one's error output, as ProcessExecutor does.
type fossil struct {
	env  *Env
	errs string
}

func (f *fossil) run(ctx context.Context, dir string, args ...string) (string, bool) {
	out, errs, ok := (&gitutil.Git{Environ: f.env.Environ}).Run(ctx, dir, append([]string{"fossil"}, args...)...)
	f.errs = errs
	return out, ok
}

// FossilDriver reads a Fossil repository: a local checkout in place, or a remote cloned into
// cache-repo-dir and opened in cache-vcs-dir.
type FossilDriver struct {
	base
	fossil         fossil
	tags, branches *Refs
	repoFile       string
	checkoutDir    string
}

// NewFossilDriver configures a fossil driver for repoConfig's url.
func NewFossilDriver(_ context.Context, env *Env, repoConfig *phpjson.Array) *FossilDriver {
	d := &FossilDriver{base: newBase(env, repoConfig), fossil: fossil{env: env}}
	d.self = d
	return d
}

// Initialize checks for fossil, finds or refreshes the checkout, and lists the refs.
func (d *FossilDriver) Initialize(ctx context.Context) error {
	if _, ok := d.fossil.run(ctx, "", "version"); !ok {
		return &MissingToolError{Tool: "fossil", Message: "fossil was not found, check that it is installed and in your PATH env.\n\n" + d.fossil.errs}
	}
	if err := d.env.Downloader.ProhibitURL(d.url, transport.SSLOptions{}); err != nil {
		return err
	}
	if IsLocalPath(d.url) && fsutil.IsDir(d.url) {
		d.checkoutDir = d.url
	} else {
		repoDir, err := d.env.Config.Get("cache-repo-dir", 0)
		if err != nil {
			return err
		}
		vcsDir, err := d.env.Config.Get("cache-vcs-dir", 0)
		if err != nil {
			return err
		}
		if !cache.IsUsable(phpjson.ToString(repoDir)) || !cache.IsUsable(phpjson.ToString(vcsDir)) {
			return &RuntimeError{"FossilDriver requires a usable cache directory, and it looks like you set it to be disabled"}
		}
		localName := nonAlnumByte.ReplaceAllString(transport.Sanitize(d.url), "-")
		d.repoFile = phpjson.ToString(repoDir) + "/" + localName + ".fossil"
		d.checkoutDir = phpjson.ToString(vcsDir) + "/" + localName + "/"
		if err := d.updateLocalRepo(ctx); err != nil {
			return err
		}
	}
	if _, err := d.Tags(ctx); err != nil {
		return err
	}
	_, err := d.Branches(ctx)
	return err
}

// updateLocalRepo pulls into the cached clone, or clones and opens it afresh.
func (d *FossilDriver) updateLocalRepo(ctx context.Context) error {
	ensureDir := func() { _ = os.MkdirAll(d.checkoutDir, 0o777) } // #nosec G301 -- Composer's cache directory mode; the umask applies.
	ensureDir()
	if !fsutil.IsWritable(filepath.Dir(strings.TrimRight(d.checkoutDir, "/"))) {
		return &RuntimeError{"Can not clone " + transport.Sanitize(d.url) + ` to access package information. The "` + d.checkoutDir + `" directory is not writable by the current user.`}
	}
	if fsutil.Exists(d.repoFile) && !fsutil.IsDir(d.repoFile) && fsutil.IsDir(d.checkoutDir) {
		if _, ok := d.fossil.run(ctx, d.checkoutDir, "info"); ok {
			if _, ok := d.fossil.run(ctx, d.checkoutDir, "pull"); !ok {
				ui.Report(d.env.IO, ui.Normal, ui.Failure("<error>Failed to update "+transport.Sanitize(d.url)+", package information from this repository may be outdated ("+transport.Sanitize(d.fossil.errs)+")</error>",
					"Can't update "+ui.Escape(transport.Sanitize(d.url)), "Pico uses its cached copy, so package versions from it may be out of date."))
			}
			return nil
		}
	}
	_ = os.RemoveAll(d.checkoutDir)
	_ = os.Remove(d.repoFile)
	ensureDir()
	if _, ok := d.fossil.run(ctx, "", "clone", "--", d.url, d.repoFile); !ok {
		return &RuntimeError{"Failed to clone " + transport.Sanitize(d.url) + " to repository " + d.repoFile + "\n\n" + transport.Sanitize(d.fossil.errs)}
	}
	if _, ok := d.fossil.run(ctx, d.checkoutDir, "open", "--nested", "--", d.repoFile); !ok {
		return &RuntimeError{"Failed to open repository " + d.repoFile + " in " + d.checkoutDir + "\n\n" + transport.Sanitize(d.fossil.errs)}
	}
	return nil
}

// RootIdentifier is trunk.
func (d *FossilDriver) RootIdentifier(context.Context) (string, error) { return "trunk", nil }

// Source is the fossil source at identifier.
func (d *FossilDriver) Source(identifier string) *phpjson.Array {
	source := phpjson.NewArray()
	source.SetString("type", "fossil")
	source.SetString("url", d.url)
	source.SetString("reference", identifier)
	return source
}

// Dist is none: fossil repositories install from source.
func (d *FossilDriver) Dist(context.Context, string) (*phpjson.Array, error) { return nil, nil }

// FileContent is fossil cat of file at identifier, nil when empty.
func (d *FossilDriver) FileContent(ctx context.Context, file, identifier string) (*string, error) {
	if strings.HasPrefix(identifier, "-") {
		return nil, &RuntimeError{"Invalid fossil identifier detected. Identifier must not start with a -, given: " + identifier}
	}
	content, _ := d.fossil.run(ctx, d.checkoutDir, "cat", "-r", identifier, "--", file)
	if strings.Trim(content, phpjson.TrimSet) == "" {
		return nil, nil
	}
	return &content, nil
}

// ChangeDate is the day composer.json last changed on the checkout, whatever the identifier, as
// Composer reads it.
func (d *FossilDriver) ChangeDate(ctx context.Context, _ string) (*time.Time, error) {
	out, _ := d.fossil.run(ctx, d.checkoutDir, "finfo", "-b", "-n", "1", "composer.json")
	parts := strings.SplitN(strings.Trim(out, phpjson.TrimSet), " ", 3)
	if len(parts) < 2 {
		return nil, nil
	}
	date, err := time.Parse(time.DateOnly, parts[1])
	if err != nil {
		return nil, &RuntimeError{"DateTimeImmutable::__construct(): Failed to parse time string (" + parts[1] + ")"}
	}
	return &date, nil
}

// Tags lists fossil's tags, branch names among them, each its own identifier.
func (d *FossilDriver) Tags(ctx context.Context) (*Refs, error) {
	if d.tags != nil {
		return d.tags, nil
	}
	tags := &Refs{}
	out, _ := d.fossil.run(ctx, d.checkoutDir, "tag", "list")
	for _, tag := range gitutil.SplitLines(out) {
		tags.Set(tag, tag)
	}
	d.tags = tags
	return tags, nil
}

// Branches lists the branches, each its own identifier.
func (d *FossilDriver) Branches(ctx context.Context) (*Refs, error) {
	if d.branches != nil {
		return d.branches, nil
	}
	branches := &Refs{}
	out, _ := d.fossil.run(ctx, d.checkoutDir, "branch", "list")
	for _, line := range gitutil.SplitLines(out) {
		branch := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "*"))
		branches.Set(branch, branch)
	}
	d.branches = branches
	return branches, nil
}

// SupportsFossil is FossilDriver::supports.
func SupportsFossil(ctx context.Context, env *Env, url string, _ bool) (bool, error) {
	return matchFold(fossilHostURL, url) || fossilPathURL.MatchString(url) || localRepository(ctx, env, url, "fossil", "info"), nil
}

// FossilDownloader is Composer's FossilDownloader: a clone in <path>.fossil opened in the package folder.
type FossilDownloader struct {
	env *Env
}

// NewFossilDownloader returns a downloader running fossil in env.
func NewFossilDownloader(env *Env) *FossilDownloader { return &FossilDownloader{env: env} }

// Download needs nothing ahead of the clone.
func (d *FossilDownloader) Download(_ context.Context, pkg SourcePackage) error {
	return eachURL(d.env, pkg, func(string) error { return nil })
}

func (d *FossilDownloader) execute(ctx context.Context, f *fossil, dir string, args ...string) (string, error) {
	out, ok := f.run(ctx, dir, args...)
	if !ok {
		if _, lookErr := gitutil.LookPath("fossil", d.env.Environ); lookErr != nil {
			return "", &MissingToolError{Tool: "fossil", Message: transport.Sanitize("Failed to execute fossil " + strings.Join(args, " ") + "\n\n" + f.errs)}
		}
		return "", &RuntimeError{transport.Sanitize("Failed to execute fossil " + strings.Join(args, " ") + "\n\n" + f.errs)}
	}
	return out, nil
}

// Install is doInstall: fossil clone into the package path with .fossil, opened in the path.
// The clone sits beside the final folder, as Composer leaves it, even when Pico fills a staging folder.
func (d *FossilDownloader) Install(ctx context.Context, pkg SourcePackage, path string) error {
	writeInline(d.env, "  - Installing <info>"+pkg.PrettyName+"</info> (<comment>"+pkg.FullPrettyVersion+"</comment>): ")
	return eachURL(d.env, pkg, func(u string) error {
		if err := checkReference(pkg.Reference); err != nil {
			return err
		}
		if err := d.env.Downloader.ProhibitURL(u, transport.SSLOptions{}); err != nil {
			return err
		}
		final := path
		if pkg.Path != "" {
			final = pkg.Path
		}
		if err := os.MkdirAll(path, 0o755); err != nil { // #nosec G301 -- a package folder in vendor.
			return err
		}
		realPath := realpathOf(path)
		f := &fossil{env: d.env}
		d.env.IO.WriteErrorAt(ui.Normal, "Cloning "+pkg.Reference)
		if _, err := d.execute(ctx, f, "", "clone", "--", u, final+".fossil"); err != nil {
			return err
		}
		if _, err := d.execute(ctx, f, realPath, "open", "--nested", "--", final+".fossil"); err != nil {
			return err
		}
		_, err := d.execute(ctx, f, realPath, "update", "--", pkg.Reference)
		return err
	})
}

// Update is doUpdate: fossil pull and fossil up to the target, then the logs in verbose mode.
func (d *FossilDownloader) Update(ctx context.Context, initial, target SourcePackage, path string) error {
	line := target.UpdateLine
	if line == "" {
		line = "Upgrading <info>" + target.PrettyName + "</info> (<comment>" + initial.FullPrettyVersion + "</comment> => <comment>" + target.FullPrettyVersion + "</comment>)"
	}
	writeInline(d.env, "  - "+line+": ")
	err := eachURL(d.env, target, func(u string) error {
		if err := checkReference(target.Reference); err != nil {
			return err
		}
		if err := d.env.Downloader.ProhibitURL(u, transport.SSLOptions{}); err != nil {
			return err
		}
		d.env.IO.WriteErrorAt(ui.Normal, " Updating to "+target.Reference)
		if !hasFossilMetadata(path) {
			return &RuntimeError{"The .fslckout file is missing from " + path + ", see https://getcomposer.org/commit-deps for more information"}
		}
		f := &fossil{env: d.env}
		if _, err := d.execute(ctx, f, realpathOf(path), "pull"); err != nil {
			return err
		}
		_, err := d.execute(ctx, f, realpathOf(path), "up", "--", target.Reference)
		return err
	})
	if err != nil || !verbose(d.env.IO) || !hasFossilMetadata(path) {
		return err
	}
	return writeCommitLogs(d.env, func(from, to string) (string, error) {
		for _, reference := range []string{from, to} {
			if err := checkReference(reference); err != nil {
				return "", err
			}
		}
		out, err := d.execute(ctx, &fossil{env: d.env}, realpathOf(path), "timeline", "-t", "ci", "-W", "0", "-n", "0", "before", to)
		if err != nil {
			return "", err
		}
		stop := regexp.MustCompile(`\d\d:\d\d:\d\d\s+\[` + regexp.QuoteMeta(to) + `\]`)
		var log strings.Builder
		for _, line := range gitutil.SplitLines(out) {
			if stop.MatchString(line) {
				break
			}
			log.WriteString(line)
		}
		return log.String(), nil
	}, initial.Reference, target.Reference)
}

func hasFossilMetadata(path string) bool {
	return fsutil.Exists(path+"/.fslckout") && !fsutil.IsDir(path+"/.fslckout") || fsutil.Exists(path+"/_FOSSIL_") && !fsutil.IsDir(path+"/_FOSSIL_")
}

// LocalChanges is getLocalChanges: fossil changes, "" when the checkout is clean.
func (d *FossilDownloader) LocalChanges(ctx context.Context, path string) (string, error) {
	if !hasFossilMetadata(path) {
		return "", nil
	}
	out, _ := (&fossil{env: d.env}).run(ctx, realpathOf(path), "changes")
	return strings.Trim(out, phpjson.TrimSet), nil
}

// Prepare is VcsDownloader::prepare with its default cleanChanges: local changes stop an update or
// uninstall, and an install starts from an empty directory.
func (d *FossilDownloader) Prepare(ctx context.Context, operation string, _ SourcePackage, path string) error {
	if operation == "install" {
		return emptyDirectory(path)
	}
	return refuseChanges(ctx, d, path)
}

// Cleanup has nothing to reapply.
func (d *FossilDownloader) Cleanup(context.Context, string, string) error { return nil }
