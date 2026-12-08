package vcs

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/ui"
)

// SourceDownloader is VcsDownloader: installs, updates and removals of a package's source checkout.
type SourceDownloader interface {
	Download(ctx context.Context, pkg SourcePackage) error
	Install(ctx context.Context, pkg SourcePackage, path string) error
	Update(ctx context.Context, initial, target SourcePackage, path string) error
	LocalChanges(ctx context.Context, path string) (string, error)
	Prepare(ctx context.Context, operation string, pkg SourcePackage, path string) error
	Cleanup(ctx context.Context, operation, path string) error
}

// SvnDownloader is Composer's SvnDownloader: checkouts of a repository path, switched on update.
type SvnDownloader struct {
	env *Env
}

// NewSvnDownloader returns a downloader running svn in env.
func NewSvnDownloader(env *Env) *SvnDownloader { return &SvnDownloader{env: env} }

var (
	svnLocalChange = lazyregexp.New(`(?m)^ *[^X ] +`)
	svnInfoURL     = lazyregexp.New(`<url>(.*)</url>`)
	svnRevisionEnd = lazyregexp.New(`@(\d+)$`)
	svnRevisionAll = lazyregexp.New(`.*@(\d+)$`)
)

func (d *SvnDownloader) write(message string) { d.env.IO.WriteErrorAt(ui.Normal, message) }

// eachURL is VcsDownloader's loop over source URLs: the next one is tried when one fails.
func eachURL(env *Env, pkg SourcePackage, try func(url string) error) error {
	if pkg.Reference == "" {
		return &ArgumentError{"Package " + pkg.PrettyName + " is missing reference information"}
	}
	urls := prepareURLs(pkg.URLs)
	for i, u := range urls {
		err := try(u)
		if err == nil {
			return nil
		}
		if i == len(urls)-1 {
			return err
		}
		env.IO.WriteErrorAt(ui.Debug, "Failed: "+err.Error())
		env.IO.WriteErrorAt(ui.Normal, "    Failed, trying the next URL")
	}
	return nil
}

// writeInline leaves the line open when the IO can, as writeError($message, false) does.
func writeInline(env *Env, message string) {
	if inline, ok := env.IO.(interface{ WriteErrorInline(string) }); ok {
		inline.WriteErrorInline(message)
		return
	}
	env.IO.WriteErrorAt(ui.Normal, message)
}

// Download is doDownload: svn needs nothing ahead of the checkout, only the program itself.
func (d *SvnDownloader) Download(ctx context.Context, pkg SourcePackage) error {
	return eachURL(d.env, pkg, func(u string) error {
		if NewSvn(d.env, u).BinaryVersion(ctx) == "" {
			return &MissingToolError{Tool: "svn", Message: "svn was not found in your PATH, skipping source download"}
		}
		return nil
	})
}

// Install is doInstall: svn co of the reference under the repository URL.
func (d *SvnDownloader) Install(ctx context.Context, pkg SourcePackage, path string) error {
	writeInline(d.env, "  - Installing <info>"+pkg.PrettyName+"</info> (<comment>"+pkg.FullPrettyVersion+"</comment>): ")
	return eachURL(d.env, pkg, func(u string) error {
		if err := checkReference(pkg.Reference); err != nil {
			return err
		}
		d.write(" Checking out " + pkg.Reference)
		_, err := d.execute(ctx, pkg, u, []string{"svn", "co"}, u+"/"+pkg.Reference, "", path)
		return err
	})
}

// Update is doUpdate: svn switch to the target reference, then the commit logs in verbose mode.
func (d *SvnDownloader) Update(ctx context.Context, initial, target SourcePackage, path string) error {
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
		if !hasSvnMetadata(path) {
			return &RuntimeError{"The .svn directory is missing from " + path + ", see https://getcomposer.org/commit-deps for more information"}
		}
		command := []string{"svn", "switch"}
		if version := NewSvn(d.env, u).BinaryVersion(ctx); versionAtLeast(version, "1.7.0") {
			command = append(command, "--ignore-ancestry")
		}
		d.write(" Checking out " + ref)
		_, err := d.execute(ctx, target, u, command, u+"/"+ref, path, "")
		return err
	})
	if err != nil || !verbose(d.env.IO) || !hasSvnMetadata(path) {
		return err
	}
	return writeCommitLogs(d.env, func(from, to string) (string, error) { return d.commitLogs(ctx, from, to, path) }, initial.Reference, target.Reference)
}

// versionAtLeast is version_compare($version, $min, '>=') for dotted numbers.
func versionAtLeast(version, min string) bool {
	a, b := strings.Split(version, "."), strings.Split(min, ".")
	for i := range max(len(a), len(b)) {
		x, y := 0, 0
		if i < len(a) {
			x, _ = strconv.Atoi(a[i])
		}
		if i < len(b) {
			y, _ = strconv.Atoi(b[i])
		}
		if x != y {
			return x > y
		}
	}
	return true
}

// writeCommitLogs is VcsDownloader::update's verbose report: the logs from one reference to the
// other, or back when there are none.
func writeCommitLogs(env *Env, logs func(from, to string) (string, error), from, to string) error {
	message := "Pulling in changes:"
	text, err := logs(from, to)
	if err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" {
		message = "Rolling back changes:"
		if text, err = logs(to, from); err != nil {
			return err
		}
	}
	if strings.TrimSpace(text) == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = "      " + strings.ReplaceAll(line, "<", `\<`)
	}
	env.IO.WriteErrorAt(ui.Verbose, "    "+message)
	env.IO.WriteErrorAt(ui.Verbose, strings.Join(lines, "\n"))
	return nil
}

// commitLogs is getCommitLogs: svn log between the two revisions, read from the checkout's URL.
func (d *SvnDownloader) commitLogs(ctx context.Context, from, to, path string) (string, error) {
	if !svnRevisionEnd.MatchString(from) || !svnRevisionEnd.MatchString(to) {
		return "Could not retrieve changes between " + from + " and " + to + " due to missing revision information", nil
	}
	info := []string{"svn", "info", "--non-interactive", "--xml", "--", path}
	util := NewSvn(d.env, "")
	output, ok := util.run(ctx, path, info...)
	if !ok {
		return "", &RuntimeError{"Failed to execute " + strings.Join(info, " ") + "\n\n" + util.errs}
	}
	m := svnInfoURL.FindStringSubmatch(output)
	if m == nil {
		return "", &RuntimeError{"Unable to determine svn url for path " + path}
	}
	command := []string{"svn", "log", "-r", svnRevisionAll.ReplaceAllString(from, "$1") + ":" + svnRevisionAll.ReplaceAllString(to, "$1"), "--incremental"}
	util = NewSvn(d.env, m[1])
	logs, err := util.ExecuteLocal(ctx, command, path, "", verbose(d.env.IO))
	if err != nil {
		return "", &RuntimeError{"Failed to execute " + strings.Join(command, " ") + "\n\n" + err.Error()}
	}
	return logs, nil
}

// execute runs an svn command with the package's credential setting, naming the package when it fails.
func (d *SvnDownloader) execute(ctx context.Context, pkg SourcePackage, baseURL string, command []string, url, cwd, path string) (string, error) {
	util := NewSvn(d.env, baseURL)
	util.SetCacheCredentials(!pkg.NoSvnAuthCache)
	output, err := util.Execute(ctx, command, url, cwd, path, verbose(d.env.IO))
	if err != nil {
		return "", &RuntimeError{pkg.PrettyName + " could not be downloaded, " + err.Error()}
	}
	return output, nil
}

func hasSvnMetadata(path string) bool { return fsutil.IsDir(path + "/.svn") }

// LocalChanges is getLocalChanges: svn status when it lists a change, "" otherwise.
func (d *SvnDownloader) LocalChanges(ctx context.Context, path string) (string, error) {
	if !hasSvnMetadata(path) {
		return "", nil
	}
	output, _ := NewSvn(d.env, "").run(ctx, path, "svn", "status", "--ignore-externals")
	if !svnLocalChange.MatchString(output) {
		return "", nil
	}
	return output, nil
}

// Prepare is VcsDownloader::prepare: an update or uninstall first deals with local changes, and an
// install starts from an empty directory.
func (d *SvnDownloader) Prepare(ctx context.Context, operation string, pkg SourcePackage, path string) error {
	switch operation {
	case "update":
		return d.cleanChanges(ctx, pkg, path, true)
	case "install":
		return emptyDirectory(path)
	case "uninstall":
		return d.cleanChanges(ctx, pkg, path, false)
	}
	return nil
}

// Cleanup has nothing to reapply: svn changes are discarded or kept, never stashed.
func (d *SvnDownloader) Cleanup(context.Context, string, string) error { return nil }

// cleanChanges is cleanChanges: local changes are discarded or refused as discard-changes and the
// user decide.
func (d *SvnDownloader) cleanChanges(ctx context.Context, pkg SourcePackage, path string, update bool) error {
	changes, err := d.LocalChanges(ctx, path)
	if err != nil || changes == "" {
		return err
	}
	if !d.env.IO.Interactive() {
		if discard, _ := d.env.Config.Get("discard-changes", 0); discard == true {
			return d.discardChanges(ctx, path)
		}
		return &RuntimeError{"Source directory " + path + " has uncommitted changes."}
	}
	lines := regexp.MustCompile(`\s*\r?\n\s*`).Split(changes, -1)
	for i, line := range lines {
		lines[i] = "    " + line
	}
	plural := "s"
	if len(lines) == 1 {
		plural = ""
	}
	shown := lines[:min(10, len(lines))]
	composer := "    <error>" + pkg.PrettyName + " has modified file" + plural + ":</error>\n" + strings.Join(shown, "\n")
	body := make([]string, len(shown))
	for i, line := range shown {
		body[i] = ui.Escape("• " + strings.TrimSpace(line))
	}
	if rest := len(lines) - 10; rest > 0 {
		more := "s"
		if rest == 1 {
			more = ""
		}
		composer += "\n    <info>" + strconv.Itoa(rest) + " more file" + more + ` modified, choose "v" to view the full list</info>`
		body = append(body, strconv.Itoa(rest)+` more. Answer "v" to see them all.`)
	}
	ui.Report(d.env.IO, ui.Normal, ui.Warning(composer, ui.Escape(pkg.PrettyName+" has local changes"), body...))
	operation := "uninstall"
	if update {
		operation = "update"
	}
	options := []ui.Choice{
		{Key: "y", Label: "Discard them", Note: "and go on with the " + operation},
		{Key: "n", Label: "Stop", Note: "and clean up by hand"},
		{Key: "v", Label: "List the changed files"},
	}
	for {
		answer, err := d.env.IO.Choose(ctx, ui.Question{Composer: "    <info>Discard changes [y,n,v,?]?</info> ",
			Title: "Discard the changes in <pico-name>" + ui.Escape(pkg.PrettyName) + "</pico-name>?", Choices: options, Initial: "n"}, "?")
		if err != nil {
			return err
		}
		switch answer {
		case "y":
			return d.discardChanges(ctx, path)
		case "n":
			return ErrUpdateAborted
		case "v":
			d.write(strings.Join(lines, "\n"))
		default:
			d.write(strings.Join([]string{
				"    y - discard changes and apply the " + operation,
				"    n - abort the " + operation + " and let you manually clean things up",
				"    v - view modified files",
				"    ? - print help",
			}, "\n"))
		}
	}
}

func (d *SvnDownloader) discardChanges(ctx context.Context, path string) error {
	util := NewSvn(d.env, "")
	if _, ok := util.run(ctx, path, "svn", "revert", "-R", "."); !ok {
		return &RuntimeError{"Could not reset changes\n\n:" + util.errs}
	}
	return nil
}
