package vcs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/cache"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// GitDriver reads a git repository: a local checkout in place, or a remote through a bare mirror
// in cache-vcs-dir.
type GitDriver struct {
	base
	git               *Git
	tags              *Refs
	branches          *Refs
	rootIdentifier    string
	repoDir           string
	mirrorHeadIsFresh bool
}

var (
	gitSuffix   = lazyregexp.New(`[\\/]\.git/?$`)
	gitTag      = lazyregexp.New(`^([a-f0-9]{40}) refs/tags/(\S+?)(\^\{\})?$`)
	remoteHEAD  = lazyregexp.New(`^ *[^/]+/HEAD `)
	gitBranch   = lazyregexp.New(`^(?:\* )? *(\S+) *([a-f0-9]+)(?: .*)?$`)
	currentHead = lazyregexp.New(`^\* +(\S+)`)
	gitURL      = lazyregexp.New(`(?i)(^git://|\.git/?$|git(?:olite)?@|//git\.|//github.com/)`)
)

// NewGitDriver configures a git driver for repoConfig's url.
func NewGitDriver(ctx context.Context, env *Env, repoConfig *phpjson.Array) *GitDriver {
	d := &GitDriver{base: newBase(env, repoConfig), git: NewGit(ctx, env)}
	d.self = d
	return d
}

// Initialize finds the repository, cloning or updating the mirror of a remote one, and lists its refs.
func (d *GitDriver) Initialize(ctx context.Context) error {
	var cacheURL string
	if IsLocalPath(d.url) {
		d.url = gitSuffix.ReplaceAllString(d.url, "")
		if !fsutil.IsDir(d.url) {
			return &RuntimeError{"Failed to read package information from " + transport.Sanitize(d.url) + " as the path does not exist"}
		}
		d.repoDir = d.url
		cacheURL, _ = fsutil.Realpath(d.url)
	} else {
		vcsDir, err := d.env.Config.Get("cache-vcs-dir", 0)
		if err != nil {
			return err
		}
		if !cache.IsUsable(phpjson.ToString(vcsDir)) {
			return &RuntimeError{"GitDriver requires a usable cache directory, and it looks like you set it to be disabled"}
		}
		d.repoDir = phpjson.ToString(vcsDir) + "/" + cache.DirName(transport.Sanitize(d.url)) + "/"
		parent := filepath.Dir(strings.TrimRight(d.repoDir, "/"))
		if err := os.MkdirAll(parent, 0o777); err != nil { // #nosec G301 -- Composer's cache directory mode; the umask applies.
			return &RuntimeError{"Can not clone " + transport.Sanitize(d.url) + ` to access package information. The "` + parent + `" directory is not writable by the current user.`}
		}
		if !fsutil.IsWritable(parent) {
			return &RuntimeError{"Can not clone " + transport.Sanitize(d.url) + ` to access package information. The "` + parent + `" directory is not writable by the current user.`}
		}
		if sshWithoutPort.MatchString(d.url) {
			return &ArgumentError{"The source URL " + transport.Sanitize(d.url) + ` is invalid, ssh URLs should have a port number after ":".` + "\n" +
				"Use ssh://git@example.com:22/path or just git@example.com:path if you do not want to provide a password or custom port."}
		}
		fresh := !fsutil.IsDir(d.repoDir)
		synced, err := d.git.SyncMirror(ctx, d.url, d.repoDir)
		if err != nil {
			return err
		}
		if !synced {
			if !fsutil.IsDir(d.repoDir) {
				return &RuntimeError{"Failed to clone " + transport.Sanitize(d.url) + " to read package information from it"}
			}
			ui.Report(d.env.IO, ui.Normal, ui.Failure("<error>Failed to update "+transport.Sanitize(d.url)+", package information from this repository may be outdated</error>",
				"Can't update "+ui.Escape(transport.Sanitize(d.url)), "Pico uses its cached copy, so package versions from it may be out of date."))
		} else {
			d.mirrorHeadIsFresh = fresh || d.git.FetchUpdatesMirrorHead()
		}
		cacheURL = d.url
	}
	if _, err := d.Tags(ctx); err != nil {
		return err
	}
	if _, err := d.Branches(ctx); err != nil {
		return err
	}
	var err error
	if d.cache, err = d.env.repoCache(cache.DirName(transport.Sanitize(cacheURL))); err != nil {
		return err
	}
	return nil
}

// cloneFallback is the git driver a hosted driver falls back to when its API refuses: url cloned with
// the user's ssh setup. A failed clone reports a card naming shown and the credentials to enter.
func cloneFallback(ctx context.Context, env *Env, url, shown, credentials, body string) (*GitDriver, error) {
	driver := NewGitDriver(ctx, env, phpjson.Pair("url", url))
	if err := driver.Initialize(ctx); err != nil {
		ui.Report(env.IO, ui.Normal, ui.Failure("<error>Failed to clone the "+shown+" repository, try running in interactive mode so that you can enter "+credentials+"</error>",
			"Can't clone "+ui.Escape(shown), body))
		return nil, err
	}
	return driver, nil
}

// RootIdentifier is the remote's default branch, or the checked out branch, or master.
func (d *GitDriver) RootIdentifier(ctx context.Context) (string, error) {
	if d.rootIdentifier != "" {
		return d.rootIdentifier, nil
	}
	d.rootIdentifier = "master"
	if !d.mirrorHeadIsFresh && !IsLocalPath(d.url) {
		if branch := d.git.MirrorDefaultBranch(ctx, d.url, d.repoDir, false); branch != "" {
			d.rootIdentifier = branch
			return branch, nil
		}
	}
	output, _ := d.git.execute(ctx, d.repoDir, "git", "branch", "--no-color")
	branches := gitutil.SplitLines(output)
	if !slices.Contains(branches, "* master") {
		for _, branch := range branches {
			if m := currentHead.FindStringSubmatch(branch); branch != "" && m != nil {
				d.rootIdentifier = m[1]
				break
			}
		}
	}
	return d.rootIdentifier, nil
}

// Source is the git source at identifier.
func (d *GitDriver) Source(identifier string) *phpjson.Array {
	source := phpjson.NewArray()
	source.SetString("type", "git")
	source.SetString("url", d.url)
	source.SetString("reference", identifier)
	return source
}

// Dist is none: git repositories install from source.
func (d *GitDriver) Dist(context.Context, string) (*phpjson.Array, error) { return nil, nil }

func checkIdentifier(identifier string) error {
	if strings.HasPrefix(identifier, "-") {
		return &RuntimeError{"Invalid git identifier detected. Identifier must not start with a -, given: " + identifier}
	}
	return nil
}

// FileContent is git show identifier:file, or nil when empty.
func (d *GitDriver) FileContent(ctx context.Context, file, identifier string) (*string, error) {
	if err := checkIdentifier(identifier); err != nil {
		return nil, err
	}
	content, _ := d.git.execute(ctx, d.repoDir, "git", "show", identifier+":"+file)
	if strings.Trim(content, phpjson.TrimSet) == "" {
		return nil, nil
	}
	return &content, nil
}

// ChangeDate is the commit date of identifier.
func (d *GitDriver) ChangeDate(ctx context.Context, identifier string) (*time.Time, error) {
	if err := checkIdentifier(identifier); err != nil {
		return nil, err
	}
	command := d.git.git.RevListCommand("-n1", "--format=%at", identifier)
	output, _ := d.git.execute(ctx, d.repoDir, command...)
	stamp := strings.Trim(d.git.git.ParseRevListOutput(output), phpjson.TrimSet)
	seconds, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil {
		return nil, &RuntimeError{"DateTimeImmutable::__construct(): Failed to parse time string (@" + stamp + ")"}
	}
	date := time.Unix(seconds, 0).UTC()
	return &date, nil
}

// Tags lists the tags, with annotated tags resolved to their commits.
func (d *GitDriver) Tags(ctx context.Context) (*Refs, error) {
	if d.tags != nil {
		return d.tags, nil
	}
	d.tags = &Refs{}
	output, _ := d.git.execute(ctx, d.repoDir, "git", "show-ref", "--tags", "--dereference")
	for _, line := range gitutil.SplitLines(output) {
		if m := gitTag.FindStringSubmatch(line); m != nil {
			d.tags.Set(m[2], m[1])
		}
	}
	return d.tags, nil
}

// Branches lists the local branches, which in a mirror are the remote's.
func (d *GitDriver) Branches(ctx context.Context) (*Refs, error) {
	if d.branches != nil {
		return d.branches, nil
	}
	branches := &Refs{}
	output, _ := d.git.execute(ctx, d.repoDir, "git", "branch", "--no-color", "--no-abbrev", "-v")
	for _, line := range gitutil.SplitLines(output) {
		if line == "" || remoteHEAD.MatchString(line) {
			continue
		}
		if m := gitBranch.FindStringSubmatch(line); m != nil && m[1][0] != '-' {
			branches.Set(m[1], m[2])
		}
	}
	d.branches = branches
	return branches, nil
}

// SupportsGit is GitDriver::supports: git-looking URLs, local git checkouts, and with deep any URL
// git ls-remote can read.
func SupportsGit(ctx context.Context, env *Env, rawURL string, deep bool) (bool, error) {
	if matchFold(gitURL, rawURL) {
		return true, nil
	}
	git := NewGit(ctx, env)
	if IsLocalPath(rawURL) {
		path := PlatformPath(rawURL)
		if !fsutil.IsDir(path) {
			return false, nil
		}
		if _, ok := git.execute(ctx, path, "git", "tag"); ok {
			return true, nil
		}
		if err := CheckOwnership(git.ErrorOutput(), path); err != nil {
			return false, err
		}
	}
	if !deep {
		return false, nil
	}
	if _, err := git.RunCommands(ctx, [][]string{{"git", "ls-remote", "--heads", "--", "%url%"}}, rawURL, os.TempDir(), false); err != nil {
		if runtimeErr := (*RuntimeError)(nil); errors.As(err, &runtimeErr) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
