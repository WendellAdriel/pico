package vcs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/cache"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpurl"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

var (
	hgVersion    = lazyregexp.New(`^.+? (\d+(?:\.\d+)+)(?:\+.*?)?\)?\r?\n`)
	hgAuthURL    = lazyregexp.New(`(?mi)^(?P<proto>ssh|https?)://(?:(?P<user>[^:@]+)(?::(?P<pass>[^:@]+))?@)?(?P<host>[^/]+)(?P<path>/.*)?`)
	hgTag        = lazyregexp.New(`^([^\s]+)\s+\d+:(.*)$`)
	hgBranch     = lazyregexp.New(`^([^\s]+)\s+\d+:([a-f0-9]+)`)
	hgBookmark   = lazyregexp.New(`^(?:[\s*]*)([^\s]+)\s+\d+:(.*)$`)
	nonAlnumByte = lazyregexp.New(`(?i)[^a-z0-9]`)
)

// Hg is Composer's Util\Hg: hg commands against a remote, retried with the stored credentials.
type Hg struct {
	env  *Env
	errs string
}

// NewHg returns an hg runner.
func NewHg(env *Env) *Hg { return &Hg{env: env} }

// run runs a command in dir and remembers its error output, as ProcessExecutor does.
func (h *Hg) run(ctx context.Context, dir string, args ...string) (string, bool) {
	out, errs, ok := (&gitutil.Git{Environ: h.env.Environ}).Run(ctx, dir, args...)
	h.errs = errs
	return out, ok
}

// Version is getVersion: the installed hg's version, "" when hg is missing.
func (h *Hg) Version(ctx context.Context) string {
	out, _, ok := (&gitutil.Git{Environ: h.env.Environ}).Run(ctx, "", "hg", "--version")
	if !ok {
		return ""
	}
	if m := hgVersion.FindStringSubmatch(out); m != nil {
		return m[1]
	}
	return ""
}

// RunCommand is runCommand: the command for url, then for url with the stored credentials of its host.
func (h *Hg) RunCommand(ctx context.Context, command func(url string) []string, url, cwd string) error {
	if err := h.env.Downloader.ProhibitURL(url, transport.SSLOptions{}); err != nil {
		return err
	}
	if _, ok := h.run(ctx, cwd, command(url)...); ok {
		return nil
	}
	var message string
	m := submatchFold(hgAuthURL, url)
	if m != nil && h.env.auth().Has(m[4]) {
		proto, user, host, path := strings.ToLower(m[1]), m[2], m[4], m[5]
		authenticated := m[1] + "://" + host + path
		if proto == "ssh" {
			if user != "" {
				authenticated = m[1] + "://" + phpurl.RawURLEncode(user) + "@" + host + path
			}
		} else {
			creds, _ := h.env.auth().Get(host)
			authenticated = m[1] + "://" + phpurl.RawURLEncode(creds.Username) + ":" + phpurl.RawURLEncode(password(creds)) + "@" + host + path
		}
		if _, ok := h.run(ctx, cwd, command(authenticated)...); ok {
			return nil
		}
		message = h.errs
	} else {
		message = "The given URL (" + transport.Sanitize(url) + ") does not match the required format (ssh|http(s)://(username:password@)example.com/path-to-repository)"
	}
	if h.Version(ctx) == "" {
		return &MissingToolError{Tool: "hg", Message: transport.Sanitize("Failed to clone " + url + ", hg was not found, check that it is installed and in your PATH env.\n\n" + h.errs)}
	}
	return &RuntimeError{transport.Sanitize("Failed to clone " + url + ", \n\n" + message)}
}

// HgDriver reads a Mercurial repository: a local one in place, or a remote through a clone in
// cache-vcs-dir.
type HgDriver struct {
	base
	hg             *Hg
	tags, branches *Refs
	rootIdentifier string
	repoDir        string
}

// NewHgDriver configures an hg driver for repoConfig's url.
func NewHgDriver(_ context.Context, env *Env, repoConfig *phpjson.Array) *HgDriver {
	d := &HgDriver{base: newBase(env, repoConfig), hg: NewHg(env)}
	d.self = d
	return d
}

// Initialize finds the repository, cloning or pulling the copy of a remote one, and lists its refs.
func (d *HgDriver) Initialize(ctx context.Context) error {
	if IsLocalPath(d.url) {
		d.repoDir = d.url
		// Composer's process runner refuses a missing working directory.
		if !fsutil.IsDir(d.repoDir) {
			return &RuntimeError{`The provided cwd "` + d.repoDir + `" does not exist.`}
		}
	} else {
		value, err := d.env.Config.Get("cache-vcs-dir", 0)
		if err != nil {
			return err
		}
		cacheDir := phpjson.ToString(value)
		if !cache.IsUsable(cacheDir) {
			return &RuntimeError{"HgDriver requires a usable cache directory, and it looks like you set it to be disabled"}
		}
		d.repoDir = cacheDir + "/" + nonAlnumByte.ReplaceAllString(transport.Sanitize(d.url), "-") + "/"
		_ = os.MkdirAll(cacheDir, 0o777) // #nosec G301 -- Composer's cache directory mode; the umask applies.
		if !fsutil.IsWritable(filepath.Dir(strings.TrimRight(d.repoDir, "/"))) {
			return &RuntimeError{"Can not clone " + transport.Sanitize(d.url) + ` to access package information. The "` + cacheDir + `" directory is not writable by the current user.`}
		}
		if err := d.env.Downloader.ProhibitURL(d.url, transport.SSLOptions{}); err != nil {
			return err
		}
		if _, ok := d.hg.run(ctx, d.repoDir, "hg", "summary"); fsutil.IsDir(d.repoDir) && ok {
			if _, ok := d.hg.run(ctx, d.repoDir, "hg", "pull"); !ok {
				ui.Report(d.env.IO, ui.Normal, ui.Failure("<error>Failed to update "+transport.Sanitize(d.url)+", package information from this repository may be outdated ("+transport.Sanitize(d.hg.errs)+")</error>",
					"Can't update "+ui.Escape(transport.Sanitize(d.url)), "Pico uses its cached copy, so package versions from it may be out of date."))
			}
		} else {
			_ = os.RemoveAll(d.repoDir)
			repoDir := d.repoDir
			if err := d.hg.RunCommand(ctx, func(url string) []string { return []string{"hg", "clone", "--noupdate", "--", url, repoDir} }, d.url, ""); err != nil {
				return err
			}
		}
	}
	if _, err := d.Tags(ctx); err != nil {
		return err
	}
	_, err := d.Branches(ctx)
	return err
}

// RootIdentifier is the tip's changeset.
func (d *HgDriver) RootIdentifier(ctx context.Context) (string, error) {
	if d.rootIdentifier == "" {
		out, _ := d.hg.run(ctx, d.repoDir, "hg", "tip", "--template", "{node}")
		if lines := gitutil.SplitLines(out); len(lines) > 0 {
			d.rootIdentifier = lines[0]
		}
	}
	return d.rootIdentifier, nil
}

// Source is the hg source at identifier.
func (d *HgDriver) Source(identifier string) *phpjson.Array {
	source := phpjson.NewArray()
	source.SetString("type", "hg")
	source.SetString("url", d.url)
	source.SetString("reference", identifier)
	return source
}

// Dist is none: hg repositories install from source.
func (d *HgDriver) Dist(context.Context, string) (*phpjson.Array, error) { return nil, nil }

func checkHgIdentifier(identifier string) error {
	if strings.HasPrefix(identifier, "-") {
		return &RuntimeError{"Invalid hg identifier detected. Identifier must not start with a -, given: " + identifier}
	}
	return nil
}

// FileContent is hg cat of file at identifier, nil when empty.
func (d *HgDriver) FileContent(ctx context.Context, file, identifier string) (*string, error) {
	if err := checkHgIdentifier(identifier); err != nil {
		return nil, err
	}
	content, _ := d.hg.run(ctx, d.repoDir, "hg", "cat", "-r", identifier, "--", file)
	if strings.Trim(content, phpjson.TrimSet) == "" {
		return nil, nil
	}
	return &content, nil
}

// ChangeDate is the changeset's date.
func (d *HgDriver) ChangeDate(ctx context.Context, identifier string) (*time.Time, error) {
	if err := checkHgIdentifier(identifier); err != nil {
		return nil, err
	}
	out, _ := d.hg.run(ctx, d.repoDir, "hg", "log", "--template", "{date|rfc3339date}", "-r", identifier)
	stamp := strings.Trim(out, phpjson.TrimSet)
	date, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		return nil, &RuntimeError{"DateTimeImmutable::__construct(): Failed to parse time string (" + stamp + ")"}
	}
	return &date, nil
}

// Tags lists the tags but tip.
func (d *HgDriver) Tags(ctx context.Context) (*Refs, error) {
	if d.tags != nil {
		return d.tags, nil
	}
	tags := &Refs{}
	out, _ := d.hg.run(ctx, d.repoDir, "hg", "tags")
	for _, line := range gitutil.SplitLines(out) {
		if m := hgTag.FindStringSubmatch(line); line != "" && m != nil && m[1] != "tip" {
			tags.Set(m[1], m[2])
		}
	}
	d.tags = tags
	return tags, nil
}

// Branches lists the bookmarks, then the named branches, which win over a bookmark of the same name.
func (d *HgDriver) Branches(ctx context.Context) (*Refs, error) {
	if d.branches != nil {
		return d.branches, nil
	}
	refs := &Refs{}
	branches := map[string]string{}
	var branchNames []string
	out, _ := d.hg.run(ctx, d.repoDir, "hg", "branches")
	for _, line := range gitutil.SplitLines(out) {
		if m := hgBranch.FindStringSubmatch(line); line != "" && m != nil && m[1][0] != '-' {
			if _, ok := branches[m[1]]; !ok {
				branchNames = append(branchNames, m[1])
			}
			branches[m[1]] = m[2]
		}
	}
	out, _ = d.hg.run(ctx, d.repoDir, "hg", "bookmarks")
	for _, line := range gitutil.SplitLines(out) {
		if m := hgBookmark.FindStringSubmatch(line); line != "" && m != nil && m[1][0] != '-' {
			refs.Set(m[1], m[2])
		}
	}
	// array_merge keeps a bookmark's place and takes the branch's identifier.
	for _, name := range branchNames {
		refs.Set(name, branches[name])
	}
	d.branches = refs
	return refs, nil
}

// SupportsHg is HgDriver::supports.
func SupportsHg(ctx context.Context, env *Env, url string, deep bool) (bool, error) {
	if matchFold(hgHostURL, url) || localRepository(ctx, env, url, "hg", "summary") {
		return true, nil
	}
	if !deep {
		return false, nil
	}
	_, ok := probe(ctx, env, "", "hg", "identify", "--", url)
	return ok, nil
}

// HgDownloader is Composer's HgDownloader: clones updated with hg pull and hg up.
type HgDownloader struct {
	env *Env
}

// NewHgDownloader returns a downloader running hg in env.
func NewHgDownloader(env *Env) *HgDownloader { return &HgDownloader{env: env} }

// Download is doDownload: hg needs nothing ahead of the clone, only the program itself.
func (d *HgDownloader) Download(ctx context.Context, pkg SourcePackage) error {
	return eachURL(d.env, pkg, func(string) error {
		if NewHg(d.env).Version(ctx) == "" {
			return &MissingToolError{Tool: "hg", Message: "hg was not found in your PATH, skipping source download"}
		}
		return nil
	})
}

// Install is doInstall: hg clone, then hg up to the reference.
func (d *HgDownloader) Install(ctx context.Context, pkg SourcePackage, path string) error {
	writeInline(d.env, "  - Installing <info>"+pkg.PrettyName+"</info> (<comment>"+pkg.FullPrettyVersion+"</comment>): ")
	return eachURL(d.env, pkg, func(u string) error {
		if err := checkReference(pkg.Reference); err != nil {
			return err
		}
		// hg clone runs in path, which VcsDownloader::prepare creates in Composer.
		if err := os.MkdirAll(path, 0o755); err != nil { // #nosec G301 -- a package folder in vendor.
			return err
		}
		hg := NewHg(d.env)
		if err := hg.RunCommand(ctx, func(url string) []string { return []string{"hg", "clone", "--", url, path} }, u, path); err != nil {
			return err
		}
		command := []string{"hg", "up", "--", pkg.Reference}
		if _, ok := hg.run(ctx, realpathOf(path), command...); !ok {
			return &RuntimeError{transport.Sanitize("Failed to execute " + strings.Join(command, " ") + "\n\n" + hg.errs)}
		}
		return nil
	})
}

func realpathOf(path string) string {
	if resolved, ok := fsutil.Realpath(path); ok {
		return resolved
	}
	return path
}

// Update is doUpdate: hg pull from the URL and hg up to the target, then the logs in verbose mode.
func (d *HgDownloader) Update(ctx context.Context, initial, target SourcePackage, path string) error {
	line := target.UpdateLine
	if line == "" {
		line = "Upgrading <info>" + target.PrettyName + "</info> (<comment>" + initial.FullPrettyVersion + "</comment> => <comment>" + target.FullPrettyVersion + "</comment>)"
	}
	writeInline(d.env, "  - "+line+": ")
	err := eachURL(d.env, target, func(u string) error {
		ref := target.Reference
		if err := checkReference(ref); err != nil {
			return err
		}
		d.env.IO.WriteErrorAt(ui.Normal, " Updating to "+ref)
		if !hasHgMetadata(path) {
			return &RuntimeError{"The .hg directory is missing from " + path + ", see https://getcomposer.org/commit-deps for more information"}
		}
		hg := NewHg(d.env)
		if err := hg.RunCommand(ctx, func(url string) []string { return []string{"hg", "pull", "--", url} }, u, path); err != nil {
			return err
		}
		return hg.RunCommand(ctx, func(string) []string { return []string{"hg", "up", "--", ref} }, u, path)
	})
	if err != nil || !verbose(d.env.IO) || !hasHgMetadata(path) {
		return err
	}
	return writeCommitLogs(d.env, func(from, to string) (string, error) {
		for _, reference := range []string{from, to} {
			if err := checkReference(reference); err != nil {
				return "", err
			}
		}
		command := []string{"hg", "log", "-r", from + ":" + to, "--style", "compact"}
		hg := NewHg(d.env)
		out, ok := hg.run(ctx, realpathOf(path), command...)
		if !ok {
			return "", &RuntimeError{transport.Sanitize("Failed to execute " + strings.Join(command, " ") + "\n\n" + hg.errs)}
		}
		return out, nil
	}, initial.Reference, target.Reference)
}

func hasHgMetadata(path string) bool { return fsutil.IsDir(path + "/.hg") }

// LocalChanges is getLocalChanges: hg st, "" when the checkout is clean.
func (d *HgDownloader) LocalChanges(ctx context.Context, path string) (string, error) {
	if !hasHgMetadata(path) {
		return "", nil
	}
	out, _ := NewHg(d.env).run(ctx, realpathOf(path), "hg", "st")
	return strings.Trim(out, phpjson.TrimSet), nil
}

// Prepare is VcsDownloader::prepare with its default cleanChanges: local changes stop an update or
// uninstall, and an install starts from an empty directory.
func (d *HgDownloader) Prepare(ctx context.Context, operation string, _ SourcePackage, path string) error {
	if operation == "install" {
		return emptyDirectory(path)
	}
	return refuseChanges(ctx, d, path)
}

// refuseChanges is VcsDownloader::cleanChanges, which fails on any local change.
func refuseChanges(ctx context.Context, d SourceDownloader, path string) error {
	changes, err := d.LocalChanges(ctx, path)
	if err != nil {
		return err
	}
	if changes != "" {
		return &RuntimeError{"Source directory " + path + " has uncommitted changes."}
	}
	return nil
}

// Cleanup has nothing to reapply.
func (d *HgDownloader) Cleanup(context.Context, string, string) error { return nil }
