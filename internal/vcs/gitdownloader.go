package vcs

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/cache"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// SourcePackage is what a source install reads from a package.
type SourcePackage struct {
	Name, PrettyName  string
	PrettyVersion     string
	FullPrettyVersion string
	Dev               bool
	// URLs is getSourceUrls: the source URL and its mirrors.
	URLs      []string
	SourceURL string
	Reference string
	// SingleUseClone is the git.single_use_clone transport option.
	SingleUseClone bool
	// Path is the package's final install path, where a fossil clone sits beside it while Pico fills a
	// staging folder.
	Path string
	// NoSvnAuthCache is the repository's svn-cache-credentials set to false.
	NoSvnAuthCache bool
	// UpdateLine is UpdateOperation::format for the update that moves to this package, when there is one.
	UpdateLine string
}

// GitDownloader is Composer's GitDownloader with VcsDownloader: source installs are private git checkouts
// in the project, filled from the cache-vcs-dir mirror when it has the reference (decision 0010).
type GitDownloader struct {
	env *Env
	git *Git
	// cached holds "url ref" pairs whose reference the mirror has, as cachedPackages does.
	cached    map[string]bool
	stashed   map[string]bool
	discarded map[string]bool
	cleaned   map[string]bool
}

// NewGitDownloader returns a downloader running git in env.
func NewGitDownloader(ctx context.Context, env *Env) *GitDownloader {
	return &GitDownloader{env: env, git: NewGit(ctx, env), cached: map[string]bool{}, stashed: map[string]bool{}, discarded: map[string]bool{}, cleaned: map[string]bool{}}
}

func (d *GitDownloader) write(message string) { d.env.IO.WriteErrorAt(ui.Normal, message) }

func (d *GitDownloader) writeInline(message string) { writeInline(d.env, message) }

func (d *GitDownloader) mirrorPath(rawURL string) string {
	dir, _ := d.env.Config.Get("cache-vcs-dir", 0)
	return phpjson.ToString(dir) + "/" + cache.DirName(transport.Sanitize(rawURL)) + "/"
}

func (d *GitDownloader) eachURL(pkg SourcePackage, try func(url string) error) error {
	return eachURL(d.env, pkg, try)
}

// checkReference is assertValidReference: a reference starting with a dash could be read as an option
// of the VCS command (7d519e57e).
func checkReference(reference string) error {
	if strings.HasPrefix(reference, "-") {
		return &RuntimeError{"Invalid source reference detected. Reference must not start with a -, given: " + reference}
	}
	return nil
}

// prepareURLs resolves local paths with realpath, keeping a file:// prefix.
func prepareURLs(urls []string) []string {
	out := slices.Clone(urls)
	for i, u := range out {
		if !IsLocalPath(u) {
			continue
		}
		path, prefix := u, ""
		if strings.HasPrefix(path, "file://") {
			path, prefix = path[len("file://"):], "file://"
		}
		if strings.Contains(path, "%") {
			if decoded, err := url.PathUnescape(path); err == nil {
				path = decoded
			}
		}
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			if absolute, err := filepath.Abs(resolved); err == nil {
				path = absolute
			}
		}
		out[i] = prefix + path
	}
	return out
}

// Download is doDownload: it syncs the mirror for remote URLs so Install can clone from it.
func (d *GitDownloader) Download(ctx context.Context, pkg SourcePackage) error {
	return d.eachURL(pkg, func(u string) error {
		if IsLocalPath(u) {
			return nil
		}
		if d.git.git.Version == "" {
			return &RuntimeError{"git was not found in your PATH, skipping source download"}
		}
		mirror := d.mirrorPath(u)
		if !d.git.git.AtLeast("2.3.0-rc0") || !cache.IsUsable(mirror) {
			return nil
		}
		d.write("  - Syncing <info>" + pkg.Name + "</info> (<comment>" + pkg.FullPrettyVersion + "</comment>) into cache")
		d.env.IO.WriteErrorAt(ui.Debug, "    Cloning to cache at "+mirror)
		if err := checkReference(pkg.Reference); err != nil {
			return err
		}
		ok, err := d.git.FetchRefOrSyncMirror(ctx, u, mirror, pkg.Reference, pkg.PrettyVersion)
		if err != nil {
			return err
		}
		if ok && fsutil.IsDir(mirror) {
			d.cached[u+" "+pkg.Reference] = true
		}
		return nil
	})
}

// HasReference reports whether pkg's reference installs with the network disabled: Install and Update
// then accept only a mirror holding it, as Composer's downloader does, not a local path or a checkout.
func (d *GitDownloader) HasReference(ctx context.Context, pkg SourcePackage) bool {
	if d.git.git.Version == "" || checkReference(pkg.Reference) != nil {
		return false
	}
	for _, u := range prepareURLs(pkg.URLs) {
		if in, _ := d.git.refInMirror(ctx, d.mirrorPath(u), pkg.Reference); !IsLocalPath(u) && in {
			return true
		}
	}
	return false
}

// FileAt reads file at pkg's reference from a local repository, the mirror or the checkout in path,
// syncing the mirror when none has the commit. The file is nil when the commit lacks it.
func (d *GitDownloader) FileAt(ctx context.Context, pkg SourcePackage, file, path string) ([]byte, error) {
	if d.git.git.Version == "" {
		return nil, &RuntimeError{"git was not found in your PATH, so " + pkg.PrettyName + "'s " + file + " cannot be read"}
	}
	repositories := func() []string {
		dirs := []string{path}
		for _, u := range prepareURLs(pkg.URLs) {
			if IsLocalPath(u) {
				dirs = append(dirs, PlatformPath(u))
			} else {
				dirs = append(dirs, d.mirrorPath(u))
			}
		}
		return dirs
	}
	read := func() ([]byte, bool) {
		for _, dir := range repositories() {
			if !fsutil.IsDir(dir) {
				continue
			}
			if _, _, ok := d.git.git.Run(ctx, dir, "git", "cat-file", "-e", pkg.Reference+"^{commit}"); !ok {
				continue
			}
			content, _, ok := d.git.git.Run(ctx, dir, "git", "show", pkg.Reference+":"+file)
			if !ok {
				return nil, true
			}
			return []byte(content), true
		}
		return nil, false
	}
	if content, found := read(); found {
		return content, nil
	}
	if err := d.Download(ctx, pkg); err != nil {
		return nil, err
	}
	if content, found := read(); found {
		return content, nil
	}
	return nil, &RuntimeError{"Pico could not find commit " + pkg.Reference + " of " + pkg.PrettyName + " to read its " + file}
}

// Install is doInstall: a clone of the mirror (or the remote), then a checkout of the reference.
func (d *GitDownloader) Install(ctx context.Context, pkg SourcePackage, path string) error {
	d.writeInline("  - Installing <info>" + pkg.PrettyName + "</info> (<comment>" + pkg.FullPrettyVersion + "</comment>): ")
	return d.eachURL(pkg, func(u string) error { return d.install(ctx, pkg, path, u) })
}

func (d *GitDownloader) install(ctx context.Context, pkg SourcePackage, path, u string) error {
	ref := pkg.Reference
	if err := checkReference(ref); err != nil {
		return err
	}
	var commands [][]string
	var message string
	if d.cached[u+" "+ref] {
		message = "Cloning " + shortHash(ref) + " from cache"
		clone := []string{"git", "clone", "--no-checkout", d.mirrorPath(u), path}
		if !pkg.SingleUseClone {
			clone = append(clone, "--dissociate", "--reference", d.mirrorPath(u))
		}
		commands = [][]string{
			clone,
			{"git", "remote", "set-url", "origin", "--", "%sanitizedUrl%"},
			{"git", "remote", "add", "composer", "--", "%sanitizedUrl%"},
		}
	} else {
		message = "Cloning " + shortHash(ref)
		commands = [][]string{
			{"git", "clone", "--no-checkout", "--", "%url%", path},
			{"git", "remote", "add", "composer", "--", "%url%"},
			{"git", "fetch", "composer"},
			{"git", "remote", "set-url", "origin", "--", "%sanitizedUrl%"},
			{"git", "remote", "set-url", "composer", "--", "%sanitizedUrl%"},
		}
		if phpjson.Truthy(d.env.getenv("COMPOSER_DISABLE_NETWORK")) {
			return &RuntimeError{"The required git reference for " + pkg.Name + " is not in cache and network is disabled, aborting"}
		}
	}
	d.write(message)
	if _, err := d.git.RunCommands(ctx, commands, u, path, true); err != nil {
		return err
	}
	if pkg.SourceURL != "" && u != pkg.SourceURL {
		d.updateOriginURL(ctx, path, pkg.SourceURL)
	} else {
		d.setPushURL(ctx, path, u)
	}
	return d.updateToCommit(ctx, pkg, path, ref)
}

// Update is doUpdate: fetch the target reference when the checkout lacks it, then check it out.
func (d *GitDownloader) Update(ctx context.Context, initial, target SourcePackage, path string) error {
	line := target.UpdateLine
	if line == "" {
		line = "Upgrading <info>" + target.PrettyName + "</info> (<comment>" + initial.FullPrettyVersion + "</comment> => <comment>" + target.FullPrettyVersion + "</comment>)"
	}
	d.writeInline("  - " + line + ": ")
	err := d.eachURL(target, func(u string) error { return d.update(ctx, target, path, u) })
	if err == nil && verbose(d.env.IO) && hasGitMetadata(path) {
		return d.writeCommitLogs(ctx, initial.Reference, target.Reference, path)
	}
	return err
}

// verbose is isVerbose. An IO other than the terminal's takes every message, so it counts as verbose.
func verbose(io transport.IO) bool {
	terminal, ok := io.(transport.TerminalIO)
	return !ok || terminal.Verbosity >= ui.Verbose
}

func (d *GitDownloader) update(ctx context.Context, target SourcePackage, path, u string) error {
	if !hasGitMetadata(path) {
		return &RuntimeError{"The .git directory is missing from " + path + ", see https://getcomposer.org/commit-deps for more information"}
	}
	ref := target.Reference
	if err := checkReference(ref); err != nil {
		return err
	}
	remote := "%url%"
	message := "Checking out " + shortHash(ref)
	if d.cached[u+" "+ref] {
		message += " from cache"
		remote = d.mirrorPath(u)
	} else if phpjson.Truthy(d.env.getenv("COMPOSER_DISABLE_NETWORK")) {
		return &RuntimeError{"The required git reference for " + target.Name + " is not in cache and network is disabled, aborting"}
	}
	d.write(message)
	if _, ok := d.git.execute(ctx, path, "git", "rev-parse", "--quiet", "--verify", ref+"^{commit}"); !ok {
		commands := [][]string{
			{"git", "remote", "set-url", "composer", "--", remote},
			{"git", "fetch", "composer"},
			{"git", "fetch", "--tags", "composer"},
		}
		if _, err := d.git.RunCommands(ctx, commands, u, path, false); err != nil {
			return err
		}
	}
	if _, err := d.git.RunCommands(ctx, [][]string{{"git", "remote", "set-url", "composer", "--", "%sanitizedUrl%"}}, u, path, false); err != nil {
		return err
	}
	if err := d.updateToCommit(ctx, target, path, ref); err != nil {
		return err
	}
	if out, ok := d.git.execute(ctx, path, "git", "remote", "-v"); ok {
		origin := remoteURL.FindStringSubmatch(firstRemote(out, "origin"))
		composer := remoteURL.FindStringSubmatch(firstRemote(out, "composer"))
		if origin != nil && composer != nil && origin[1] == composer[1] && composer[1] != target.SourceURL && target.SourceURL != "" {
			d.updateOriginURL(ctx, path, target.SourceURL)
		}
	}
	return nil
}

var remoteURL = lazyregexp.New(`^\S+\s+(\S+)`)

func firstRemote(output, name string) string {
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(line, name) && len(line) > len(name) && (line[len(name)] == ' ' || line[len(name)] == '\t') {
			return line
		}
	}
	return ""
}

var (
	fullHash      = lazyregexp.New(`^[a-f0-9]{40}$`)
	devAffixes    = lazyregexp.New(`(?i)(?:^dev-|(?:\.x)?-dev$)`)
	historyAdvice = "It looks like the commit hash is not available in the repository, maybe "
)

// updateToCommit checks out reference: as a remote branch when it names one, as the branch the pretty
// version names reset to a commit, or as the reference itself.
func (d *GitDownloader) updateToCommit(ctx context.Context, pkg SourcePackage, path, reference string) error {
	if err := checkReference(reference); err != nil {
		return err
	}
	var force []string
	if d.discarded[path] || d.stashed[path] {
		force = []string{"-f"}
	}
	branch := devAffixes.ReplaceAllString(pkg.PrettyVersion, "")
	if strings.HasPrefix(branch, "-") {
		return &RuntimeError{"Invalid branch name detected. Branch must not start with a -, given: " + branch}
	}
	run := func(args ...string) bool {
		_, ok := d.git.execute(ctx, path, args...)
		return ok
	}
	branches, haveBranches := d.git.execute(ctx, path, "git", "branch", "-r")
	hasRemoteBranch := func(name string) bool {
		return haveBranches && regexp.MustCompile(`(?m)^\s+composer/`+regexp.QuoteMeta(name)+`\n?$`).MatchString(branches)
	}
	if !fullHash.MatchString(reference) && hasRemoteBranch(reference) {
		checkout := append(append([]string{"git", "checkout"}, force...), "-B", branch, "composer/"+reference, "--")
		if run(checkout...) && run("git", "reset", "--hard", "composer/"+reference, "--") {
			return nil
		}
	}
	if fullHash.MatchString(reference) {
		if haveBranches && !hasRemoteBranch(branch) && hasRemoteBranch("v"+branch) {
			branch = "v" + branch
		}
		fallback := append(append([]string{"git", "checkout"}, force...), "-B", branch, "composer/"+branch, "--")
		if (run("git", "checkout", branch, "--") || run(fallback...)) && run("git", "reset", "--hard", reference, "--") {
			return nil
		}
	}
	first := append(append([]string{"git", "checkout"}, force...), reference, "--")
	second := []string{"git", "reset", "--hard", reference, "--"}
	if run(first...) && run(second...) {
		return nil
	}
	extra := ""
	if strings.Contains(d.git.ErrorOutput(), reference) {
		ui.Report(d.env.IO, ui.Normal, ui.Warning("    <warning>"+reference+" is gone (history was rewritten?)</warning>",
			ui.Escape(reference+" is gone"), "The repository's history may have been rewritten."))
		cause := "the tag was recreated"
		if pkg.Dev {
			cause = "the commit was removed from the branch"
		}
		extra = "\n" + historyAdvice + cause + `? Run "composer update ` + pkg.PrettyName + `" to resolve this.`
	}
	command := strings.Join(first, " ") + " && " + strings.Join(second, " ")
	return &RuntimeError{transport.Sanitize("Failed to execute " + command + "\n\n" + d.git.ErrorOutput() + extra)}
}

func (d *GitDownloader) updateOriginURL(ctx context.Context, path, u string) {
	d.git.execute(ctx, path, "git", "remote", "set-url", "origin", "--", u)
	d.setPushURL(ctx, path, u)
}

// setPushURL points the push URL of a GitHub checkout at ssh or https, as github-protocols allows.
func (d *GitDownloader) setPushURL(ctx context.Context, path, u string) {
	pattern := regexp.MustCompile(`^(?:https?|git)://` + d.git.domainsPattern("github-domains") + `/([^/]+)/([^/]+?)(?:\.git)?$`)
	m := pattern.FindStringSubmatch(u)
	if m == nil {
		return
	}
	push := "git@" + m[1] + ":" + m[2] + "/" + m[3] + ".git"
	if !slices.Contains(d.env.strings("github-protocols"), "ssh") {
		push = "https://" + m[1] + "/" + m[2] + "/" + m[3] + ".git"
	}
	d.git.execute(ctx, path, "git", "remote", "set-url", "--push", "origin", "--", push)
}

func (d *GitDownloader) writeCommitLogs(ctx context.Context, from, to, path string) error {
	for _, reference := range []string{from, to} {
		if err := checkReference(reference); err != nil {
			return err
		}
	}
	logs := func(a, b string) string {
		args := d.git.git.RevListCommand(append([]string{"--format=%h - %an: %s", a + ".." + b}, d.git.git.NoShowSignatureFlags()...)...)
		out, ok := d.git.execute(ctx, path, args...)
		if !ok {
			return ""
		}
		return d.git.git.ParseRevListOutput(out)
	}
	message, text := "Pulling in changes:", logs(from, to)
	if strings.TrimSpace(text) == "" {
		message, text = "Rolling back changes:", logs(to, from)
	}
	if strings.TrimSpace(text) == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = "      " + strings.ReplaceAll(line, "<", `\<`)
	}
	d.env.IO.WriteErrorAt(ui.Verbose, "    "+message)
	d.env.IO.WriteErrorAt(ui.Verbose, strings.Join(lines, "\n"))
	return nil
}

func shortHash(ref string) string {
	if fullHash.MatchString(ref) {
		return ref[:10]
	}
	return ref
}

func hasGitMetadata(path string) bool { return fsutil.IsDir(filepath.Join(path, ".git")) }

// LocalChanges is getLocalChanges: modified tracked files, or "" when the checkout is clean.
func (d *GitDownloader) LocalChanges(ctx context.Context, path string) (string, error) {
	if !hasGitMetadata(path) {
		return "", nil
	}
	out, ok := d.git.execute(ctx, path, "git", "status", "--porcelain", "--untracked-files=no")
	if !ok {
		return "", &RuntimeError{"Failed to execute git status --porcelain --untracked-files=no\n\n" + d.git.ErrorOutput()}
	}
	return strings.TrimSpace(out), nil
}

var showRefHead = lazyregexp.New(`(?mi)^([a-f0-9]+) HEAD$`)

// UnpushedChanges is getUnpushedChanges: the diff between the current branch and its remote copy, or a
// note when no remote has the branch.
func (d *GitDownloader) UnpushedChanges(ctx context.Context, path string) (string, error) {
	if !hasGitMetadata(path) {
		return "", nil
	}
	showRef := func() (string, error) {
		out, ok := d.git.execute(ctx, path, "git", "show-ref", "--head", "-d")
		if !ok {
			return "", &RuntimeError{"Failed to execute git show-ref --head -d\n\n" + d.git.ErrorOutput()}
		}
		return strings.TrimSpace(out), nil
	}
	refs, err := showRef()
	if err != nil {
		return "", err
	}
	head := showRefHead.FindStringSubmatch(refs)
	if head == nil {
		return "", nil
	}
	var candidates []string
	for _, m := range regexp.MustCompile(`(?mi)^`+regexp.QuoteMeta(head[1])+` refs/heads/(.+)$`).FindAllStringSubmatch(refs, -1) {
		candidates = append(candidates, m[1])
	}
	if len(candidates) == 0 {
		return "", nil
	}
	branch := candidates[0]
	unpushed, found := "", false
	notFound := false
	for pass := 0; pass <= 1; pass++ {
		var remotes []string
		for _, candidate := range candidates {
			matches := regexp.MustCompile(`(?mi)^[a-f0-9]+ refs/remotes/((?:[^/]+)/`+regexp.QuoteMeta(candidate)+`)$`).FindAllStringSubmatch(refs, -1)
			if len(matches) > 0 {
				for _, m := range matches {
					remotes = append(remotes, m[1])
				}
				branch = candidate
				break
			}
		}
		if len(remotes) == 0 {
			unpushed, found = "Branch "+branch+" could not be found on any remote and appears to be unpushed", true
			notFound = true
		} else {
			if notFound {
				unpushed, found = "", false
			}
			for _, remote := range remotes {
				out, ok := d.git.execute(ctx, path, "git", "diff", "--name-status", remote+"..."+branch, "--")
				if !ok {
					return "", &RuntimeError{"Failed to execute git diff --name-status " + remote + "..." + branch + " --\n\n" + d.git.ErrorOutput()}
				}
				out = strings.TrimSpace(out)
				if !found || len(out) < len(unpushed) {
					unpushed, found = out, true
				}
			}
		}
		if unpushed != "" && pass == 0 {
			d.git.execute(ctx, path, "git", "fetch", "--all")
			if refs, err = showRef(); err != nil {
				return "", err
			}
		}
		if unpushed == "" {
			break
		}
	}
	return unpushed, nil
}

// ErrUpdateAborted is the answer "n" to the discard prompt.
var ErrUpdateAborted = errors.New("Update aborted")

// CleanChanges is cleanChanges: before an update or uninstall, unpushed commits stop it and local
// changes are discarded, stashed or refused as discard-changes and the user decide.
func (d *GitDownloader) CleanChanges(ctx context.Context, pkg SourcePackage, path string, update bool) error {
	unpushed, err := d.UnpushedChanges(ctx, path)
	if err != nil {
		return err
	}
	discard, _ := d.env.Config.Get("discard-changes", 0)
	if unpushed != "" && (d.env.IO.Interactive() || discard != true) {
		return &RuntimeError{"Source directory " + path + " has unpushed changes on the current branch: \n" + unpushed}
	}
	changes, err := d.LocalChanges(ctx, path)
	if err != nil || changes == "" {
		return err
	}
	if !d.env.IO.Interactive() {
		switch {
		case discard == true:
			return d.discardChanges(ctx, path)
		case discard == "stash" && update:
			return d.stashChanges(ctx, path)
		}
		return &RuntimeError{"Source directory " + path + " has uncommitted changes."}
	}
	return d.askAboutChanges(ctx, pkg, path, changes, update)
}

func (d *GitDownloader) askAboutChanges(ctx context.Context, pkg SourcePackage, path, changes string, update bool) error {
	lines := regexp.MustCompile(`\s*\r?\n\s*`).Split(changes, -1)
	for i, line := range lines {
		lines[i] = "    " + line
	}
	shown := lines[:min(10, len(lines))]
	composer := "    <error>" + pkg.PrettyName + " has modified files:</error>\n" + strings.Join(shown, "\n")
	body := make([]string, len(shown))
	for i, line := range shown {
		body[i] = ui.Escape("• " + strings.TrimSpace(line))
	}
	if len(lines) > 10 {
		composer += "\n    <info>" + strconv.Itoa(len(lines)-10) + ` more files modified, choose "v" to view the full list</info>`
		body = append(body, strconv.Itoa(len(lines)-10)+` more. Answer "v" to see them all.`)
	}
	ui.Report(d.env.IO, ui.Normal, ui.Warning(composer, ui.Escape(pkg.PrettyName+" has local changes"), body...))
	operation, choices := "uninstall", "y,n,v,d,"
	options := []ui.Choice{
		{Key: "y", Label: "Discard them", Note: "and go on with the " + operation},
		{Key: "n", Label: "Stop", Note: "and clean up by hand"},
		{Key: "v", Label: "List the changed files"},
		{Key: "d", Label: "Show the diff"},
	}
	if update {
		operation, choices = "update", "y,n,v,d,s,"
		options[0].Note = "and go on with the update"
		options = append(options, ui.Choice{Key: "s", Label: "Stash them", Note: "and reapply them after the update"})
	}
	for {
		answer, err := d.env.IO.Choose(ctx, ui.Question{Composer: "    <info>Discard changes [" + choices + "?]?</info> ",
			Title: "Discard the changes in <pico-name>" + ui.Escape(pkg.PrettyName) + "</pico-name>?", Choices: options, Initial: "n"}, "?")
		if err != nil {
			return err
		}
		switch {
		case answer == "y":
			return d.discardChanges(ctx, path)
		case answer == "s" && update:
			return d.stashChanges(ctx, path)
		case answer == "n":
			return ErrUpdateAborted
		case answer == "v":
			d.write(strings.Join(lines, "\n"))
		case answer == "d":
			out, ok := d.git.execute(ctx, path, "git", "diff", "HEAD")
			if !ok {
				return &RuntimeError{"Could not view diff\n\n:" + out}
			}
			d.write(out)
		default:
			help := []string{
				"    y - discard changes and apply the " + operation,
				"    n - abort the " + operation + " and let you manually clean things up",
				"    v - view modified files",
				"    d - view local modifications (diff)",
			}
			if update {
				help = append(help, "    s - stash changes and try to reapply them after the update")
			}
			d.write(strings.Join(append(help, "    ? - print help"), "\n"))
		}
	}
}

func (d *GitDownloader) discardChanges(ctx context.Context, path string) error {
	for _, args := range [][]string{{"git", "clean", "-df"}, {"git", "reset", "--hard"}} {
		if out, ok := d.git.execute(ctx, path, args...); !ok {
			return &RuntimeError{"Could not reset changes\n\n:" + out}
		}
	}
	d.discarded[path] = true
	return nil
}

func (d *GitDownloader) stashChanges(ctx context.Context, path string) error {
	if out, ok := d.git.execute(ctx, path, "git", "stash", "--include-untracked"); !ok {
		return &RuntimeError{"Could not stash changes\n\n:" + out}
	}
	d.stashed[path] = true
	return nil
}

// Prepare is VcsDownloader::prepare: an update or uninstall first deals with local changes, and an
// install starts from an empty directory.
func (d *GitDownloader) Prepare(ctx context.Context, operation string, pkg SourcePackage, path string) error {
	switch operation {
	case "update":
		if err := d.CleanChanges(ctx, pkg, path, true); err != nil {
			return err
		}
		d.cleaned[path] = true
	case "install":
		return emptyDirectory(path)
	case "uninstall":
		return d.CleanChanges(ctx, pkg, path, false)
	}
	return nil
}

// Cleanup is VcsDownloader::cleanup: after an update, stashed changes are applied again.
func (d *GitDownloader) Cleanup(ctx context.Context, operation, path string) error {
	if operation != "update" || !d.cleaned[path] {
		return nil
	}
	delete(d.cleaned, path)
	delete(d.discarded, path)
	if !d.stashed[path] {
		return nil
	}
	delete(d.stashed, path)
	d.write("    <info>Re-applying stashed changes</info>")
	if _, ok := d.git.execute(ctx, path, "git", "stash", "pop"); !ok {
		return &RuntimeError{"Failed to apply stashed changes:\n\n" + d.git.ErrorOutput()}
	}
	return nil
}

func emptyDirectory(path string) error {
	entries, err := os.ReadDir(path)
	if errors.Is(err, os.ErrNotExist) {
		return os.MkdirAll(path, 0o755)
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(path, e.Name())); err != nil {
			return err
		}
	}
	return nil
}
