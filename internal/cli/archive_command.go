package cli

import (
	"crypto/sha1" // #nosec G505 -- Composer names archives with a sha1 of the source reference.
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/archive"
	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/exclude"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// runArchive is ArchiveCommand::execute: pre-archive-cmd, the archive of the root package or of the
// package named, then post-archive-cmd once it was written.
func runArchive(c *Context) error {
	c.IO.Wording = PicoWording
	started := time.Now()
	p, err := c.loadProject("archive", false, nil)
	if err != nil && !projectOptional(c, err) {
		return err
	}
	var config *composerconfig.Config
	if p != nil {
		config = p.Config
	} else if config, err = c.createConfig(getwd(c.Env)); err != nil {
		return err
	}
	// Only an option left out falls back to the config: an empty one fails as in Composer.
	format, given := c.Input.Option("format").(string)
	if !given {
		value, _ := config.Get("archive-format", 0)
		format = phpjson.ToString(value)
	}
	dest, given := c.Input.Option("dir").(string)
	if !given {
		value, _ := config.Get("archive-dir", 0)
		dest = phpjson.ToString(value)
	}
	name, _ := c.Input.Argument("package").(string)
	versionArg, _ := c.Input.Argument("version").(string)
	a := &archiver{c: c, p: p, config: config, format: format, dest: dest, ignoreFilters: c.Input.OptionBool("ignore-filters")}
	a.fileName, a.named = c.Input.Option("file").(string)
	if drawsReports(c.IO) {
		detail := ui.ManifestName()
		if name != "" {
			detail = strings.TrimSpace(name + " " + versionArg)
		}
		a.view = startReport(c, "archive", detail+" · "+format)
	}
	if p != nil {
		if err := c.commandEvent(p); err != nil {
			return err
		}
		if err := a.dispatch("pre-archive-cmd"); err != nil {
			return err
		}
	}
	if err := a.run(name, versionArg); err != nil {
		return err
	}
	if p != nil {
		if err := a.dispatch("post-archive-cmd"); err != nil {
			return err
		}
	}
	if a.view != nil {
		a.drawn(started)
	}
	return nil
}

// archiver holds one archive run: what to archive and where, and what it wrote.
type archiver struct {
	c                    *Context
	p                    *project.Project
	view                 *reportView
	config               *composerconfig.Config
	format, dest         string
	fileName             string
	named, ignoreFilters bool
	// spaced is set once a line printed under the header.
	spaced bool
	// What was archived, for the drawn report.
	label, target, folder string
	kept, excluded        int
	size                  int64
}

func (a *archiver) run(name, versionArg string) error {
	var pkg packages.Interface
	if name != "" {
		found, err := a.selectPackage(name, versionArg)
		if err != nil || found == nil {
			return err
		}
		pkg = found
	} else {
		if a.p == nil {
			_, err := a.c.loadProject("archive", false, nil)
			return err
		}
		pkg = a.p.Root
	}
	if a.view == nil {
		a.c.IO.WriteError(`<info>Creating the archive into "` + a.dest + `".</info>`)
	}
	return a.archive(pkg, name == "")
}

// selectPackage is ArchiveCommand::selectPackage: the package from the installed and the project's
// repositories, or the default ones outside a project, and the best one when several match.
func (a *archiver) selectPackage(name, versionArg string) (packages.Interface, error) {
	io := a.c.IO
	if a.view == nil {
		io.WriteError("<info>Searching for the specified package.</info>")
	}
	var repos []repository.Repository
	minStability := "stable"
	if a.p != nil {
		repos = append([]repository.Repository{a.p.Local}, a.p.Repos.Repositories()...)
		minStability = a.p.Root.Data().MinimumStability
	} else {
		_, named, err := defaultRepos(a.c, "archive")
		if err != nil {
			return nil, err
		}
		names := make([]string, len(named))
		for i, repo := range named {
			repos, names[i] = append(repos, repo.Repo), repo.Name
		}
		if a.view == nil {
			io.WriteError("No composer.json found in the current directory, searching packages from " + strings.Join(names, ", "))
		}
	}
	var constraint version.Constraint
	if versionArg != "" {
		if match := stabilitySuffix.FindStringSubmatch(versionArg); match != nil {
			stability, err := version.NormalizeStability(match[1])
			if err != nil {
				return nil, err
			}
			minStability, versionArg = stability, versionArg[:len(versionArg)-len(match[0])]
		}
		var err error
		if constraint, err = version.ParseConstraints(versionArg); err != nil {
			return nil, err
		}
	}
	set := resolve.NewRepositorySet(minStability, nil, nil, nil, nil, nil)
	if err := set.AddRepository(repository.NewComposite(repos...)); err != nil {
		return nil, err
	}
	found, err := set.FindPackages(strings.ToLower(name), constraint, 0)
	if err != nil {
		return nil, err
	}
	switch {
	case len(found) > 1:
		selector, err := resolve.NewVersionSelector(set, nil)
		if err != nil {
			return nil, err
		}
		pkg, err := selector.FindBestCandidate(strings.ToLower(name), versionArg, minStability, platform.IgnoreNothing(), 0, nil)
		if err != nil {
			return nil, err
		}
		if pkg == nil {
			pkg = found[0]
		}
		alternatives := make([]string, len(found))
		for i, other := range found {
			alternatives[i] = packages.PrettyString(other)
		}
		if a.view == nil {
			io.WriteError("<info>Found multiple matches, selected " + packages.PrettyString(pkg) + ".</info>")
			io.WriteError("Alternatives were " + strings.Join(alternatives, ", ") + ".")
			io.WriteError("<comment>Please use a more specific constraint to pick a different package.</comment>")
		} else {
			a.step("Found " + ui.Escape(packages.PrettyString(pkg)) + "  <pico-muted>" + ui.Escape(fmt.Sprintf("%d versions match; pass a version to pick another", len(found))) + "</pico-muted>")
		}
		return pkg, nil
	case len(found) == 1:
		if a.view == nil {
			io.WriteError("<info>Found an exact match " + packages.PrettyString(found[0]) + ".</info>")
		} else {
			a.step("Found " + ui.Escape(packages.PrettyString(found[0])))
		}
		return found[0], nil
	}
	notice := ui.Failure("<error>Could not find a package matching "+name+".</error>", ui.Escape(name)+" was not found",
		"No repository has a package named "+ui.Escape(name)+" that matches the version.").
		WithTry("pico search "+ui.Escape(strings.SplitN(name, "/", 2)[0]), "pico repository list")
	if a.view != nil {
		a.view.card(notice.Card)
		a.view.flush()
	} else {
		ui.Report(io, ui.Normal, notice)
	}
	return nil, &ExitError{Code: 1}
}

var stabilitySuffix = lazyregexp.New(`(?i)@(stable|RC|beta|alpha|dev)$`)

// archive is ArchiveManager::archive: the root package from the project folder, any other package fetched
// into a temporary folder first, written to dest under Composer's file name.
func (a *archiver) archive(pkg packages.Interface, root bool) error {
	if a.format == "" {
		return errors.New("Format must be specified")
	}
	if !slices.Contains(archive.Formats, a.format) {
		return fmt.Errorf("No archiver found to support %s format", a.format)
	}
	data := pkg.Data()
	archiveName, excludes := data.ArchiveName, archiveExcludes(data.ArchiveExcludes)
	var source string
	if root {
		source = getwd(a.c.Env)
		a.label = "the root package"
	} else {
		dir, err := os.MkdirTemp("", "composer_archive")
		if err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(dir) }()
		source = filepath.Join(dir, "package")
		if err := a.place(pkg, source); err != nil {
			return err
		}
		if raw, err := os.ReadFile(filepath.Join(source, "composer.json")); err == nil { // #nosec G304 -- the fetched package's manifest.
			name, rules := packageArchiveSettings(raw)
			if name != "" {
				archiveName = &name
			}
			if len(rules) > 0 {
				excludes = rules
			}
		}
		a.label = packages.PrettyString(pkg)
	}
	parts := filenameParts(pkg, archiveName)
	if a.named {
		parts = [][2]string{{"base", a.fileName}}
	}
	base := partsName(parts)
	if a.dest == "" {
		return errors.New(" does not exist and could not be created: ")
	}
	if err := os.MkdirAll(a.dest, 0o777); err != nil { // #nosec G301 -- Filesystem::ensureDirectoryExists.
		return err
	}
	realDest, ok := fsutil.Realpath(a.dest)
	if !ok {
		return fmt.Errorf("Could not realpath() the archive folder %q", a.dest)
	}
	a.target = filepath.Join(realDest, base+"."+a.format)
	if err := os.MkdirAll(filepath.Dir(a.target), 0o777); err != nil { // #nosec G301 -- a --file with folders.
		return err
	}
	rules := append(previousArchives(parts), excludes...)
	kept, excluded, err := exclude.ArchiveFiles(source, rules, a.ignoreFilters)
	if err != nil {
		return err
	}
	if a.kept, err = archive.Write(a.target, a.format, source, kept); err != nil {
		return err
	}
	cwd := getwd(a.c.Env)
	shown := fsutil.FindShortestPath(cwd, a.target, true, false)
	if len(shown) >= len(a.target) {
		shown = a.target
	}
	if a.view != nil {
		a.excluded, a.folder = excluded, filepath.Dir(shown)
		if !a.ignoreFilters {
			a.step("Applied .gitattributes and archive excludes")
		}
		if info, err := os.Stat(a.target); err == nil {
			a.size = info.Size()
		}
		return nil
	}
	a.c.IO.WriteErrorInline("Created: ")
	a.c.IO.Write(shown)
	return nil
}

// place fetches a package into dir as DownloadManager::download and install do. On a color terminal its
// lines give way to one step.
func (a *archiver) place(pkg packages.Interface, dir string) error {
	p := a.p
	if p == nil {
		// Outside a project the installers come from the global config, through an empty project.
		file := filepath.Join(filepath.Dir(dir), "composer.json")
		if err := os.WriteFile(file, []byte(`{"name": "__root__", "version": "1.0.0"}`), 0o600); err != nil {
			return err
		}
		var err error
		if p, err = a.c.openProjectIn("archive", file, getwd(a.c.Env), false, nil); err != nil {
			return err
		}
	}
	installers, err := p.CreateInstallers()
	if err != nil {
		return err
	}
	manager := installers.Manager
	manager.VendorDir = filepath.Join(filepath.Dir(dir), "vendor")
	// FileDownloader downloads into vendor-dir/composer, which stays behind, as Composer leaves it.
	if distType := pkg.Data().DistType; distType != nil && *distType != "path" {
		vendorDir, _ := a.config.Get("vendor-dir", 0)
		if err := os.MkdirAll(filepath.Join(phpjson.ToString(vendorDir), "composer"), 0o777); err != nil { // #nosec G301 -- PHP's mkdir default; the umask applies.
			return err
		}
	}
	if a.view == nil {
		return manager.Place(pkg, dir)
	}
	quiet := &quietView{}
	previous := a.c.IO.View
	a.c.IO.View = quiet
	err = manager.Place(pkg, dir)
	a.c.IO.View = previous
	for _, card := range quiet.cards {
		a.view.card(card)
	}
	if err == nil {
		a.step("Downloaded " + ui.Escape(packages.PrettyString(pkg)))
	}
	return err
}

// step prints a done step under the header.
func (a *archiver) step(text string) {
	a.space()
	a.c.IO.Write("  <pico-success>" + checkMark(a.c.IO) + "</pico-success> " + text)
}

// space leaves the blank line under the header before the first step or script line.
func (a *archiver) space() {
	if a.view != nil && !a.spaced {
		a.spaced = true
		a.c.IO.Write("")
	}
}

// dispatch runs an archive script event with dev mode off, as dispatchScript's default.
func (a *archiver) dispatch(event string) error {
	if d, err := a.p.Scripts(); err == nil && d.Listens(event) {
		a.space()
	}
	return a.p.DispatchScript(event, false)
}

// quietView keeps the warnings of a fetch drawn as a step, and drops Composer's progress lines.
type quietView struct{ cards []ui.Card }

func (q *quietView) Event(ui.Event)                     {}
func (q *quietView) Message(ui.Verbosity, string)       {}
func (q *quietView) Close(bool)                         {}
func (q *quietView) Notice(_ ui.Verbosity, n ui.Notice) { q.cards = append(q.cards, n.Card) }

// drawn ends a color terminal run: the excludes step, the Archive panel and the summary.
func (a *archiver) drawn(started time.Time) {
	io := a.c.IO
	files := fmt.Sprintf("%d included", a.kept)
	if a.excluded > 0 {
		files += fmt.Sprintf(", %d excluded", a.excluded)
	}
	rows := []reportRow{
		{cells: []string{badge("pico-muted", "file"), "<pico-name>" + ui.Escape(filepath.Base(a.target)) + "</pico-name>"}},
		{cells: []string{badge("pico-muted", "folder"), ui.Escape(a.folder)}},
		{cells: []string{badge("pico-muted", "files"), files}},
		{cells: []string{badge("pico-muted", "size"), ui.Escape(humanBytes(uint64(a.size)))}}, // #nosec G115 -- a file size is never negative.
	}
	a.view.section("Archive", rows)
	a.view.addSummary(badge("pico-success", checkMark(io)+" Archived "+ui.Escape(a.label)), badge("pico-muted", ui.FormatElapsed(time.Since(started))))
	a.view.flush()
}

func archiveExcludes(list *phpjson.Array) []string {
	var rules []string
	for _, value := range list.Values() {
		rules = append(rules, phpjson.ToString(value))
	}
	return rules
}

// packageArchiveSettings reads archive.name and archive.exclude from a fetched package's composer.json,
// which replace the repository's, as ArchiveManager does when they are not empty.
func packageArchiveSettings(raw []byte) (string, []string) {
	data, err := phpjson.Decode(raw, true)
	if err != nil {
		return "", nil
	}
	settings, _ := phpjson.Path(data, "archive").(*phpjson.Array)
	if settings == nil {
		return "", nil
	}
	name := ""
	if value, _ := settings.GetString("name"); phpjson.Truthy(value) {
		name = phpjson.ToString(value)
	}
	var rules []string
	if value, _ := settings.GetString("exclude"); phpjson.Truthy(value) {
		if list, ok := value.(*phpjson.Array); ok {
			rules = archiveExcludes(list)
		}
	}
	return name, rules
}

var (
	unsafeArchiveName = lazyregexp.New(`(?i)[^a-z0-9-_]`)
	fullSHA1          = lazyregexp.New(`^[a-f0-9]{40}$`)
)

// filenameParts is ArchiveManager::getPackageFilenameParts, in order.
func filenameParts(pkg packages.Interface, archiveName *string) [][2]string {
	data := pkg.Data()
	base := unsafeArchiveName.ReplaceAllString(pkg.Name(), "-")
	if archiveName != nil {
		base = *archiveName
	}
	parts := [][2]string{{"base", base}}
	if ref := data.DistReference; ref != nil && fullSHA1.MatchString(*ref) {
		parts = append(parts, [2]string{"dist_reference", *ref})
		if data.DistType != nil {
			parts = append(parts, [2]string{"dist_type", *data.DistType})
		}
	} else {
		parts = append(parts, [2]string{"version", pkg.PrettyVersion()})
		if ref != nil {
			parts = append(parts, [2]string{"dist_reference", *ref})
		}
	}
	if ref := data.SourceReference; ref != nil {
		sum := sha1.Sum([]byte(*ref)) // #nosec G401 -- a file name part, as Composer computes it.
		parts = append(parts, [2]string{"source_reference", hex.EncodeToString(sum[:])[:6]})
	}
	for i := range parts {
		parts[i][1] = strings.ReplaceAll(parts[i][1], "/", "-")
	}
	return parts
}

func partsName(parts [][2]string) string {
	values := make([]string, len(parts))
	for i, part := range parts {
		values[i] = part[1]
	}
	return strings.Join(values, "-")
}

// previousArchives is buildExcludePatterns: the archives of this package in every format, so archiving
// into the package's own folder leaves earlier ones out.
func previousArchives(parts [][2]string) []string {
	base := parts[0][1]
	if len(parts) > 1 {
		base += "-*"
	}
	patterns := make([]string, len(archive.Formats))
	for i, format := range archive.Formats {
		patterns[i] = base + "." + format
	}
	return patterns
}
