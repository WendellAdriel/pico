package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/policy"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// show is one run of ShowCommand: the repository it reads and what it needs from the project, which is
// nil when show --platform runs without a composer.json.
type show struct {
	c *Context
	p *project.Project
	// repo is the InstalledRepository, and repos what show lists and looks packages up in: repo itself,
	// or with --all and --available the repositories packages come from as well.
	repo  *repository.Installed
	repos repository.Repository
	// lockedRepo is the lock's repository when show reads it, and platform the platform with --platform.
	// platformRepo is the platform that --all, --available and the latest lookups compare against.
	lockedRepo   repository.Repository
	platform     *repository.Platform
	platformRepo *repository.Platform
	format       string
	// latest is whether show looks up each package's newest version, with cooldown withholding releases.
	latest   bool
	cooldown *policy.List
	set      *resolve.RepositorySet
	selector *resolve.VersionSelector
	// view draws the text output on a color terminal (decision 0016), and is nil otherwise.
	view *reportView
}

// runShow is ShowCommand::execute: the installed, locked, platform, root or available packages, with their
// latest versions for --latest and --outdated.
func runShow(c *Context) error {
	in, io := c.Input, c.IO
	io.Wording = PicoWording
	var view *reportView
	if drawsReports(io) && in.OptionString("format") == "text" {
		name := c.App.reportName
		if name == "" {
			name = "show"
		}
		detail, _ := in.Argument("package").(string)
		view = startReport(c, name, detail)
	}
	var facts func() (*platform.Facts, error)
	if in.OptionBool("platform") || in.OptionBool("latest") || in.OptionBool("outdated") || in.OptionBool("all") || in.OptionBool("available") {
		facts = project.StartPlatformProbe(c.Ctx, environOf(c.Env), c.Env.Getenv)
	}
	p, loadErr := c.loadProject("show", false, facts)
	if loadErr != nil && !projectOptional(c, loadErr) {
		return loadErr
	}

	if in.OptionBool("installed") && !in.OptionBool("self") {
		io.Notify(ui.Normal, ui.Warning(`<warning>You are using the deprecated option "installed". Only installed packages are shown by default now. The --all option can be used to show all packages.</warning>`,
			"--installed does nothing", "show lists installed packages by default. To list every package, use --all."))
	}
	latest := in.OptionBool("latest") || in.OptionBool("outdated")
	if ignore, _ := in.Option("ignore").([]string); !in.OptionBool("outdated") && len(ignore) > 0 {
		io.Notify(ui.Normal, ui.Warning(`<warning>You are using the option "ignore" for action other than "outdated", it will be ignored.</warning>`,
			"--ignore needs --outdated", "It only filters the outdated list, so this run ignores it."))
	}
	all, available, tree := in.OptionBool("all"), in.OptionBool("available"), in.OptionBool("tree")
	only := 0
	for _, name := range []string{"patch-only", "minor-only", "major-only"} {
		if in.OptionBool(name) {
			only++
		}
	}
	format := in.OptionString("format")
	var usage string
	switch {
	case in.OptionBool("direct") && (all || available || in.OptionBool("platform")):
		usage = "The --direct (-D) option is not usable in combination with --all, --platform (-p) or --available (-a)"
	case tree && (all || available):
		usage = "The --tree (-t) option is not usable in combination with --all or --available (-a)"
	case only > 1:
		usage = "Only one of --major-only, --minor-only or --patch-only can be used at once"
	case tree && latest:
		usage = "The --tree (-t) option is not usable in combination with --latest (-l)"
	case tree && in.OptionBool("path"):
		usage = "The --tree (-t) option is not usable in combination with --path (-P)"
	case format != "text" && format != "json":
		usage = fmt.Sprintf(`Unsupported format "%s". See help for supported formats.`, format)
	}
	if usage != "" {
		io.WriteError(usage)
		return &ExitError{Code: 1}
	}

	s := &show{c: c, p: p, format: format, view: view}
	single, versions, done, err := s.selectRepository(loadErr)
	if done || err != nil {
		return err
	}
	if s.repos == nil {
		s.repos = s.repo
	}
	if p != nil {
		if err := c.commandEvent(p); err != nil {
			return err
		}
	}
	if latest && p == nil {
		io.WriteError(`No composer.json found in the current directory, disabling "latest" option`)
		latest = false
	}
	if s.latest = latest; latest {
		if s.platformRepo == nil {
			if s.platformRepo, err = s.platformRepository(); err != nil {
				return err
			}
		}
		if s.cooldown, err = s.showCooldown(); err != nil {
			return err
		}
	}
	filter, hasFilter := in.Argument("package").(string)
	if single == nil && hasFilter && !strings.Contains(filter, "*") {
		var constraint version.Constraint
		v, versionGiven := in.Argument("version").(string)
		if versionGiven {
			if constraint, err = version.ParseConstraints(v); err != nil {
				return err
			}
		}
		if single, versions, err = s.findPackage(filter, constraint, versionGiven); err != nil {
			return err
		}
		if single == nil {
			return ui.Failure(`Package "`+filter+`" not found`+s.notFoundHint(filter)+".", ui.Escape("No package matches "+filter)).WithTry("<pico-name>pico show</pico-name> <pico-muted>lists the installed packages</pico-muted>").Err()
		}
		if in.OptionBool("direct") && !slices.Contains(s.rootRequires(), single.Name()) {
			return ui.Failure(`Package "`+single.Name()+`" is installed but not a direct dependent of the root package.`, ui.Escape(single.Name()+" isn't a direct dependency"), "Another package requires it, and --direct shows only what "+ui.Escape(ui.ManifestName())+" requires.").Err()
		}
	}

	if single != nil {
		if tree {
			node, err := s.packageTree(single)
			if err != nil {
				return err
			}
			return s.writeTrees([]*phpjson.Array{node})
		}
		var newest packages.Interface
		var held *withheldRelease
		if s.latest {
			if newest, held, err = s.findLatest(single); err != nil {
				return err
			}
		}
		switch {
		case in.OptionBool("path"):
			err = s.writeSinglePath(single)
		case format == "json":
			err = s.writePackageJSON(single, versions, newest, held)
		default:
			err = s.writePackageInfo(single, versions, newest, held)
		}
		if err == nil && in.OptionBool("outdated") && in.OptionBool("strict") && newest != nil &&
			fullPrettyVersion(newest) != fullPrettyVersion(single) && !newest.Data().IsAbandoned() {
			return &ExitError{Code: 1}
		}
		return err
	}
	if tree {
		return s.writeTreeList()
	}
	var pattern *regexp.Regexp
	if hasFilter {
		pattern = regexp.MustCompile("(?i)^" + strings.ReplaceAll(regexp.QuoteMeta(filter), `\*`, ".*?") + "$")
	}
	return s.writeList(pattern)
}

// projectOptional is whether Composer's tryComposer would go on without a project after err, as it does
// when composer.json is missing or fails the schema.
func projectOptional(c *Context, err error) bool {
	if errors.As(err, new(*jsonfile.ValidationError)) {
		return true
	}
	file, fileErr := composerconfig.ComposerFile(composerconfig.Env(c.Env.Getenv))
	return fileErr == nil && !fsutil.Exists(file)
}

// selectRepository picks the repository for the mode, or the root package itself for --self. done means
// the command already finished, as --self --name-only does.
func (s *show) selectRepository(loadErr error) (single packages.Interface, versions []showVersion, done bool, err error) {
	in, io := s.c.Input, s.c.IO
	self, locked := in.OptionBool("self"), in.OptionBool("locked")
	switch {
	case self && !in.OptionBool("installed") && !locked:
		if s.p == nil {
			return nil, nil, false, loadErr
		}
		root := packages.Clone(s.p.Root)
		if in.OptionBool("name-only") {
			io.Write(root.Name())
			return nil, nil, true, nil
		}
		if phpjson.Truthy(in.Argument("package")) {
			return nil, nil, false, ui.Failure("You cannot use --self together with a package name", "--self takes no package name").Err()
		}
		rootRepo, err := repository.NewRootPackage(root)
		if err != nil {
			return nil, nil, false, err
		}
		s.repo, err = repository.NewInstalled(rootRepo)
		return root, []showVersion{{root.PrettyVersion(), root.Version()}}, false, err
	case in.OptionBool("platform"):
		if s.platform, err = s.platformRepository(); err != nil {
			return nil, nil, false, err
		}
		s.platformRepo = s.platform
		s.repo, err = repository.NewInstalled(s.platform)
	case in.OptionBool("available"):
		if s.platformRepo, err = s.platformRepository(); err != nil {
			return nil, nil, false, err
		}
		installed := []repository.Repository{s.platformRepo}
		var available []repository.Repository
		if s.p != nil {
			available = s.p.Repos.Repositories()
			installed = append(installed, s.p.Local)
		} else if available, err = s.defaultRepositories(); err != nil {
			return nil, nil, false, err
		}
		s.repos = repository.NewComposite(available...)
		s.repo, err = repository.NewInstalled(installed...)
	case in.OptionBool("all"):
		if s.platformRepo, err = s.platformRepository(); err != nil {
			return nil, nil, false, err
		}
		if s.p == nil {
			defaults, err := s.defaultRepositories()
			if err != nil {
				return nil, nil, false, err
			}
			if s.repo, err = repository.NewInstalled(s.platformRepo); err != nil {
				return nil, nil, false, err
			}
			s.repos = repository.NewComposite(append([]repository.Repository{s.repo}, defaults...)...)
			return nil, nil, false, nil
		}
		installed := []repository.Repository{s.p.Local, s.platformRepo}
		if s.p.IsLocked() {
			if s.lockedRepo, err = s.p.LockedRepository(true); err != nil {
				return nil, nil, false, err
			}
			installed = append([]repository.Repository{s.lockedRepo}, installed...)
		}
		if s.repo, err = repository.NewInstalled(installed...); err != nil {
			return nil, nil, false, err
		}
		// Composer filters the installed packages by canonical: false, so a name found there still
		// shows the versions the other repositories offer.
		options := phpjson.NewArray()
		options.SetString("canonical", false)
		filtered, err := repository.NewFilter(s.repo, options)
		if err != nil {
			return nil, nil, false, err
		}
		s.repos = repository.NewComposite(append([]repository.Repository{filtered}, s.p.Repos.Repositories()...)...)
	case locked:
		if s.p == nil {
			return nil, nil, false, project.ErrShowNeedsLock
		}
		s.repo, err = s.p.ShowLocked(self, in.OptionBool("no-dev"))
		if err == nil {
			s.lockedRepo = s.repo.Repositories()[0]
		}
	default:
		if s.p == nil {
			return nil, nil, false, loadErr
		}
		if s.repo, err = s.p.ShowInstalled(self, in.OptionBool("no-dev")); err != nil {
			return nil, nil, false, err
		}
		err = s.warnNothingInstalled()
	}
	return nil, nil, false, err
}

// defaultRepositories are the default repositories for --all and --available without a project.
func (s *show) defaultRepositories() ([]repository.Repository, error) {
	c := s.c
	_, named, err := defaultRepos(c, "show")
	if err != nil {
		return nil, err
	}
	repos := make([]repository.Repository, len(named))
	names := make([]string, len(named))
	for i, repo := range named {
		repos[i], names[i] = repo.Repo, repo.Name
	}
	c.IO.WriteError("No composer.json found in the current directory, showing available packages from " + strings.Join(names, ", "))
	return repos, nil
}

// platformRepository is the platform with config.platform applied, or as probed without a project.
func (s *show) platformRepository() (*repository.Platform, error) {
	if s.p != nil {
		repo, _, err := s.p.PlatformRepository()
		return repo, err
	}
	facts, err := project.StartPlatformProbe(s.c.Ctx, environOf(s.c.Env), s.c.Env.Getenv)()
	if err != nil {
		return nil, err
	}
	real, err := platform.New(facts, nil)
	if err != nil {
		return nil, err
	}
	return repository.NewPlatform(real)
}

// warnNothingInstalled warns when nothing is installed although the root requires packages.
func (s *show) warnNothingInstalled() error {
	installed, err := s.repo.Packages()
	if err != nil || len(installed) > 0 {
		return err
	}
	for _, linkType := range []string{packages.Require, packages.DevRequire} {
		for _, link := range s.p.Root.Links(linkType) {
			if !packages.IsPlatformPackage(link.Target) {
				s.c.IO.Notify(ui.Normal, ui.Warning("<warning>No dependencies installed. Try running composer install or update.</warning>",
					"Nothing is installed yet", ui.Escape(ui.ManifestName())+" lists packages, but vendor/ doesn't have them.").WithTry("pico install"))
				return nil
			}
		}
	}
	return nil
}

func (s *show) rootRequires() []string {
	if s.p == nil {
		return nil
	}
	return s.p.RootRequires()
}

// notFoundHint is the end of the error for a package show cannot find.
func (s *show) notFoundHint(name string) string {
	in := s.c.Input
	hint := ""
	if in.OptionBool("locked") {
		hint += " in lock file"
	}
	if dir := in.OptionString("working-dir"); dir != "" {
		hint += " in " + dir + "/composer.json"
	}
	if packages.IsPlatformPackage(name) && !in.OptionBool("platform") {
		hint += ", try using --platform (-p) to show platform packages"
	}
	if !in.OptionBool("all") && !in.OptionBool("available") {
		hint += ", try using --available (-a) to show all available packages"
	}
	return hint
}

// showVersion is one entry of the versions getPackage finds: the pretty and the normalized version.
type showVersion struct{ pretty, normalized string }

// findPackage is ShowCommand::getPackage: the installed package matching name and constraint, preferring
// the one in the repository when no version was asked for, and every version found. The repository is
// the installed one, so the pool holds only what it lists.
func (s *show) findPackage(name string, constraint version.Constraint, versionGiven bool) (packages.Interface, []showVersion, error) {
	name = strings.ToLower(name)
	set := resolve.NewRepositorySet("dev", nil, nil, nil, nil, nil)
	set.AllowInstalledRepositories()
	if err := set.AddRepository(s.repos); err != nil {
		return nil, nil, err
	}
	var pool *resolve.Pool
	var err error
	if packages.IsPlatformPackage(name) {
		pool, err = set.CreatePoolWithAllPackages()
	} else {
		pool, err = set.CreatePoolForPackages([]string{name}, nil)
	}
	if err != nil {
		return nil, nil, err
	}
	var matched packages.Interface
	var versions []showVersion
	var literals []int
	for _, pkg := range pool.WhatProvides(name, constraint) {
		// The default branch's 9999999-dev alias stands for the branch itself when it has no branch-alias.
		if alias, ok := pkg.(*packages.Alias); ok && alias.Version() == version.DefaultBranchAlias {
			pkg = alias.AliasOf()
		}
		if !versionGiven {
			if has, err := s.repo.HasPackage(pkg); err != nil {
				return nil, nil, err
			} else if has {
				matched = pkg
			}
		}
		versions = addShowVersion(versions, pkg.PrettyVersion(), pkg.Version())
		literals = append(literals, pkg.ID())
	}
	if matched == nil && len(literals) > 0 {
		preferred := resolve.NewDefaultPolicy(false, false, nil).SelectPreferredPackages(pool, literals, "")
		matched = pool.LiteralToPackage(preferred[0])
	}
	return matched, versions, nil
}

// addShowVersion sets a PHP array entry: a known pretty version keeps its place and takes the new value.
func addShowVersion(versions []showVersion, pretty, normalized string) []showVersion {
	for i, v := range versions {
		if v.pretty == pretty {
			versions[i].normalized = normalized
			return versions
		}
	}
	return append(versions, showVersion{pretty, normalized})
}

// isComplete is whether pkg is a CompletePackageInterface, which has a description, homepage and more.
func isComplete(pkg packages.Interface) bool {
	return pkg.Data().Kind != packages.KindPackage
}

// installPath is the path getInstallPath gives, resolved as realpath does: ok is false for a package
// without one, and resolved is false when the path does not exist.
func (s *show) installPath(pkg packages.Interface) (path string, ok, resolved bool) {
	if s.p == nil {
		return "", false, false
	}
	if path, ok = s.p.InstallPath(pkg); !ok {
		return "", false, false
	}
	real, err := realpath(path)
	return real, true, err == nil
}

func realpath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// terminalWidth is BaseCommand::getTerminalWidth: one column less on Windows, at least 80 elsewhere.
func terminalWidth(c *Context) int {
	if runtime.GOOS == "windows" {
		return c.App.width - 1
	}
	return max(80, c.App.width)
}

// strtok is strtok(s, "\r\n") for one call: the first line that is not empty, or "".
func strtok(s string) string {
	for line := range strings.FieldsFuncSeq(s, func(r rune) bool { return r == '\r' || r == '\n' }) {
		return line
	}
	return ""
}

// writeJSON prints a value as Composer's JsonFile::encode does. Composer writes it through the formatter
// unescaped, which drops the tags in a disabled platform package's description.
func (s *show) writeJSON(v any) error {
	encoded, err := jsonfile.Encode(v, jsonfile.DefaultIndent)
	if err != nil {
		return err
	}
	s.c.IO.Write(encoded)
	return nil
}
