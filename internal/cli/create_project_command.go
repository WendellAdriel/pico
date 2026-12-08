package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/manifest"
	"github.com/WendellAdriel/pico/internal/manifestname"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/picoconfig"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/policy"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/script"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// vcsFolders are the folders CreateProjectCommand removes from a project installed from source.
var vcsFolders = []string{".svn", "_svn", "CVS", "_darcs", ".arch-params", ".monotone", ".bzr", ".git", ".hg", ".fslckout", "_FOSSIL_"}

var versionStability = lazyregexp.New(`(?i)^[^,\s]*?@(stable|RC|beta|alpha|dev)$`)

// runCreateProject is CreateProjectCommand::execute and installProject: the package placed in a new
// folder, its composer.json edited by --add-repository and --require, then its dependencies installed.
// The project keeps composer.json and the lock rules of decision 0002.
func runCreateProject(c *Context) error {
	in, io := c.Input, c.IO
	io.Wording = PicoWording
	applyEnvOptions(c)
	cwd := getwd(c.Env)
	settings, err := c.createConfig(cwd)
	if err != nil {
		return err
	}
	preferSource, preferDist, err := preferredInstall(settings, in)
	if err != nil {
		return err
	}
	// getPreferredInstallOptions with keepVcsRequiresPreferSource: --keep-vcs installs from source.
	if in.OptionBool("keep-vcs") {
		install, _ := in.Option("prefer-install").(string)
		preferSource, preferDist = true, in.OptionBool("prefer-dist") || install == "dist"
	}
	if in.OptionBool("dev") {
		io.Notify(ui.Normal, ui.Warning(`<warning>You are using the deprecated option "dev". Dev packages are installed by default now.</warning>`,
			"--dev does nothing", "Dev packages install by default. The option will be removed in a future version."))
	}
	if in.OptionBool("no-custom-installers") {
		io.Notify(ui.Normal, ui.Warning(`<warning>You are using the deprecated option "no-custom-installers". Use "no-plugins" instead.</warning>`,
			"--no-custom-installers is deprecated", "Use --no-plugins instead."))
		c.App.NoPlugins = true
	}
	name, _ := in.Argument("package").(string)
	// Without a package the project here is the one to install, which pico.yaml may generate.
	var tracked *manifest.Tracked
	if name == "" {
		if tracked, err = syncManifest(c.Ctx, c.Env, "install", true); err != nil {
			return err
		}
	}
	// Composer loads the project here before the command runs as well, so its warnings print as often.
	if file, err := composerconfig.ComposerFile(composerconfig.Env(c.Env.Getenv)); err == nil && fsutil.Exists(inDirectory(cwd, file)) {
		_, _ = c.openProject("create-project", file, false, nil)
	}
	cp := &projectCreator{c: c, cwd: cwd, drawn: drawsReports(io), name: name, preferSource: preferSource, preferDist: preferDist}
	cp.version, _ = in.Argument("version").(string)
	directory, hasDirectory := in.Argument("directory").(string)
	if io.Interactive && in.OptionBool("ask") {
		if name == "" {
			return errors.New(`Not enough arguments (missing: "package").`)
		}
		parts := strings.SplitN(strings.ToLower(name), "/", 2)
		if cp.drawn {
			cp.header(name)
		}
		answer, err := io.Ask(c.Ctx, ui.Question{Composer: "New project directory [<comment>" + parts[len(parts)-1] + "</comment>]: ",
			Title: "Project folder", Body: ui.Escape("Where to create the project, relative to " + tildePath(c.Env, cwd) + ".")}, cp.defaultFolder())
		if err != nil {
			return err
		}
		directory, hasDirectory = answer, answer != ""
	}
	if name == "" {
		// Without a package, Composer installs the project in the working directory.
		if cp.drawn {
			cp.openView()
			cp.view.Detail = ui.Escape(ui.ManifestName())
		}
		defer cp.closeView(true)
		err := cp.install(cwd, false)
		if tracked != nil {
			err = errors.Join(err, tracked.Finish())
		}
		return err
	}
	if !hasDirectory {
		directory = filepath.Join(cwd, cp.defaultFolder())
	}
	directory = strings.TrimRight(directory, `/\`)
	if !filepath.IsAbs(directory) {
		directory = cwd + string(filepath.Separator) + directory
	}
	cp.dir = directory
	if cp.drawn {
		detail := strings.TrimSpace(name + " " + cp.version)
		cp.header(detail + " " + arrow(io) + " " + cp.shownDir())
		cp.openView()
	}
	defer cp.closeView(true)
	// Composer's signal handler removes the new project's folder when the run is interrupted.
	defer func() {
		if cp.madeDir && errors.As(context.Cause(c.Ctx), new(script.SignalCause)) {
			_ = os.RemoveAll(cp.dir)
		}
	}()
	fromVCS, err := cp.installRoot()
	if err != nil {
		return err
	}
	// Once the root package is in place, an interrupt keeps the folder, as Composer unregisters its handler.
	cp.madeDir = false
	return cp.install(cwd, fromVCS)
}

// projectCreator holds one create-project run.
type projectCreator struct {
	c *Context
	// cwd is where the run started, and dir the new project's folder.
	cwd, dir string
	// madeDir is set from when dir exists until the root package is in it, so an interrupt then removes it.
	madeDir                  bool
	drawn                    bool
	name, version            string
	preferSource, preferDist bool
	// root is the package the project was created from.
	root packages.Interface
	view *ui.CommandView
}

// header prints the drawn header once; a later call does nothing, as a run prints one header.
func (cp *projectCreator) header(detail string) {
	cp.c.IO.WriteHeader(ui.Header("pico", "create-project", ui.Escape(detail)))
}

// defaultFolder is the package's name without its vendor, as the folder Composer creates by default.
func (cp *projectCreator) defaultFolder() string {
	pairs := parseNameVersionPairs([]string{cp.name})
	parts := strings.SplitN(strings.ToLower(pairs[0].name), "/", 2)
	return parts[len(parts)-1]
}

// shownDir is the project folder relative to the working directory, or with the home as ~ outside it.
func (cp *projectCreator) shownDir() string {
	if rel, err := filepath.Rel(cp.cwd, cp.dir); err == nil && filepath.IsLocal(rel) {
		return rel
	}
	return tildePath(cp.c.Env, cp.dir)
}

// installRoot is installRootPackage: it picks the package's version and places it in the project folder.
// It reports whether the package came from source, with its VCS history.
func (cp *projectCreator) installRoot() (bool, error) {
	c, in, io := cp.c, cp.c.Input, cp.c.IO
	pairs := parseNameVersionPairs([]string{cp.name})
	name := strings.ToLower(pairs[0].name)
	if cp.version == "" && pairs[0].hasVersion {
		cp.version = pairs[0].version
	}
	if !cp.drawn {
		io.WriteError(`<info>Creating a "` + cp.name + `" project at "` + fsutil.FindShortestPath(cp.cwd, cp.dir, true, false) + `"</info>`)
	}
	if info, err := os.Stat(cp.dir); err == nil {
		if !info.IsDir() {
			return false, ui.Failure(`Cannot create project directory at "`+cp.dir+`", it exists as a file.`, ui.Escape(cp.shownDir()+" is a file"),
				ui.Escape("create-project needs a new or empty folder, so nothing was changed.")).WithTry(ui.Escape("pico create-project " + cp.name + " <another-folder>")).Err()
		}
		if entries, err := os.ReadDir(cp.dir); err != nil || len(entries) > 0 {
			return false, ui.Failure(`Project directory "`+cp.dir+`" is not empty.`, ui.Escape(cp.shownDir()+" is not empty"),
				ui.Escape("create-project only writes into a new or empty folder, so nothing in "+tildePath(c.Env, cp.dir)+" was changed.")).
				WithTry(ui.Escape("pico create-project " + cp.name + " <another-folder>")).Err()
		}
	}
	stability, err := cp.stability()
	if err != nil {
		return false, err
	}

	// The installers and the platform come from the global config, through an empty project.
	tmp, err := os.MkdirTemp("", "pico-create-project")
	if err != nil {
		return false, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	manifest := `{"name": "pico/create-project", "version": "1.0.0"}`
	if in.OptionBool("no-secure-http") {
		manifest = `{"name": "pico/create-project", "version": "1.0.0", "config": {"secure-http": false}}`
	}
	if err := os.WriteFile(filepath.Join(tmp, "composer.json"), []byte(manifest), 0o600); err != nil {
		return false, err
	}
	p, err := c.openProjectIn("create-project", filepath.Join(tmp, "composer.json"), cp.cwd, false, nil)
	if err != nil {
		return false, err
	}
	if !cp.drawn {
		// Composer passes every setting to its new instance as a root package's config, home included.
		io.Notify(ui.Normal, ui.Warning(`<warning>Ignoring the "home" config set in the root package, use the COMPOSER_HOME env var to change it.</warning>`,
			"The home setting comes from COMPOSER_HOME", "Set COMPOSER_HOME to change where Pico keeps its global files."))
	}
	pkg, err := cp.selectPackage(p, name, stability)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(cp.dir, 0o777); err != nil { // #nosec G301 -- Composer's mode; the umask applies.
		return false, err
	}
	cp.madeDir = true
	// A default branch shows as its branch, not as 9999999-dev.
	if alias, ok := pkg.(*packages.Alias); ok && pkg.PrettyVersion() == version.DefaultBranchAlias {
		pkg = alias.AliasOf()
	}
	if !cp.drawn {
		io.WriteError("<info>Installing " + pkg.Name() + " (" + resolve.FullPrettyVersion(pkg, false, resolve.DisplaySourceRefIfDev) + ")</info>")
		if c.App.NoPlugins {
			io.WriteError("<info>Plugins have been disabled.</info>")
		}
	}
	if alias, ok := pkg.(*packages.Alias); ok {
		pkg = alias.AliasOf()
	}
	if err := cp.place(p, pkg); err != nil {
		return false, err
	}
	cp.root = pkg
	fromVCS := phpjson.Deref(pkg.Data().InstallationSource) == "source"
	if !cp.drawn {
		io.WriteError("<info>Created project in " + cp.dir + "</info>")
	}
	if err := c.Env.Chdir(cp.dir); err != nil {
		return false, err
	}
	// COMPOSER is meant for another project, unless this one has no composer.json to read instead.
	if _, set := c.Env.Getenv("COMPOSER"); set && fsutil.Exists(filepath.Join(cp.dir, "composer.json")) {
		_ = c.Env.Unsetenv("COMPOSER")
	}
	// Cards and the install's lines name the new project's files from here on.
	ui.SetProjectFiles(projectFiles(c.Env))
	return fromVCS, c.Env.Setenv("COMPOSER_ROOT_VERSION", pkg.PrettyVersion())
}

// stability is the --stability option, or the stability of the version asked for.
func (cp *projectCreator) stability() (string, error) {
	stability, given := cp.c.Input.Option("stability").(string)
	if !given {
		switch match := versionStability.FindStringSubmatch(cp.version); {
		case cp.version == "":
			stability = "stable"
		case match != nil:
			stability = match[1]
		default:
			stability = version.ParseStability(cp.version)
		}
	}
	return version.NormalizeStability(stability)
}

// selectPackage finds the best version of name in the repositories --repository names, or the default
// ones, as installRootPackage does.
func (cp *projectCreator) selectPackage(p *project.Project, name, stability string) (packages.Interface, error) {
	c, in := cp.c, cp.c.Input
	repos, err := cp.repositories(p)
	if err != nil {
		return nil, err
	}
	set := resolve.NewRepositorySet(stability, nil, nil, nil, nil, nil)
	if err := set.AddRepository(repository.NewComposite(repos...)); err != nil {
		return nil, err
	}
	platformRepo, phpRelease, err := p.PlatformRepository()
	if err != nil {
		return nil, err
	}
	selector, err := resolve.NewVersionSelector(set, platformRepo)
	if err != nil {
		return nil, err
	}
	selector.PHPVersion = phpRelease
	policyConfig, err := p.PolicyConfig(in.OptionBool("no-blocking") || in.OptionBool("no-security-blocking"), in.OptionBool("no-cooldown"))
	if err != nil {
		return nil, err
	}
	if policyConfig.Enabled && policyConfig.Cooldown.ShouldBlock(policy.ScopeUpdate) {
		selector.Cooldown = &policyConfig.Cooldown
	}
	filter := platformFilter(in)
	pkg, err := selector.FindBestCandidate(name, cp.version, stability, filter, 0, c.IO)
	if err != nil || pkg != nil {
		return pkg, err
	}
	message := "Could not find package " + name + " with stability " + stability
	if cp.version != "" {
		message = "Could not find package " + name + " with version " + cp.version
	}
	body := "No repository has a version of " + name + " that matches " + cp.version + "."
	if cp.version == "" {
		body = "No repository has a " + stability + " version of " + name + "."
	}
	// installRootPackage's order: a version for another platform, then one in the cooldown.
	if !filter.IgnoresAll() {
		if found, err := selector.FindBestCandidate(name, cp.version, stability, platform.IgnoreAll(), 0, nil); err != nil {
			return nil, err
		} else if found != nil {
			return nil, ui.Failure(message+" in a version installable using your PHP version, PHP extensions and Composer version.", ui.Escape(name+" doesn't fit this platform"),
				"No version that matches works with this PHP and its extensions.").WithTry("<pico-muted>pass</pico-muted> --ignore-platform-reqs <pico-muted>to skip the check</pico-muted>").Err()
		}
	}
	if selector.Cooldown != nil {
		if found, err := selector.WithoutCooldown().FindBestCandidate(name, cp.version, stability, filter, 0, nil); err != nil {
			return nil, err
		} else if found != nil {
			return nil, ui.Failure(message+` that is past the cooldown period configured in "policy.cooldown". `+resolve.CooldownRemedy,
				ui.Escape("Every version of "+name+" is in the cooldown"), "Every version that matches was published too recently.").
				WithTry(ui.Escape("pico create-project "+cp.name+" --no-cooldown") + " <pico-muted>for a one-off bypass</pico-muted>").Err()
		}
	}
	notice := ui.Failure(message+".", ui.Escape(name+" was not found"), ui.Escape(body)).WithTry("pico search " + ui.Escape(strings.SplitN(name, "/", 2)[0]))
	return nil, notice.Err()
}

// repositories are the ones --repository names, Packagist left out when one of them disables it, or the
// default ones. A path repository mirrors the package unless it sets symlink.
func (cp *projectCreator) repositories(p *project.Project) ([]repository.Repository, error) {
	given := givenRepositories(cp.c.Input)
	if len(given) == 0 {
		return p.Repos.Repositories(), nil
	}
	configs := phpjson.NewArray()
	for _, repo := range given {
		repoConfig, err := repository.ConfigFromString(repo, true)
		if err != nil {
			return nil, err
		}
		if disablesPackagist(repoConfig) {
			continue
		}
		if phpjson.Path(repoConfig, "type") == "path" && phpjson.Path(repoConfig, "options.symlink") == nil {
			options, ok := phpjson.Path(repoConfig, "options").(*phpjson.Array)
			if !ok {
				options = phpjson.NewArray()
				repoConfig.SetString("options", options)
			}
			options.SetString("symlink", false)
		}
		configs.Append(repoConfig)
	}
	named, err := repository.CreateRepos(p.Repos, configs)
	if err != nil {
		return nil, err
	}
	repos := make([]repository.Repository, len(named))
	for i, repo := range named {
		repos[i] = repo.Repo
	}
	return repos, nil
}

// givenRepositories is --repository, or the deprecated --repository-url when it is empty.
func givenRepositories(in *Input) []string {
	given := inputList(in.Option("repository"))
	if url, ok := in.Option("repository-url").(string); ok && len(given) == 0 {
		given = []string{url}
	}
	return given
}

// disablesPackagist reports a {"packagist": false} or {"packagist.org": false} repository.
func disablesPackagist(config *phpjson.Array) bool {
	if config.Len() != 1 {
		return false
	}
	key := config.Keys()[0].String()
	return (key == "packagist" || key == "packagist.org") && phpjson.Path(config, key) == false
}

// place fetches the package into the project folder as ProjectInstaller does. On a color terminal its
// lines give way to one step.
func (cp *projectCreator) place(p *project.Project, pkg packages.Interface) error {
	installers, err := p.CreateInstallers()
	if err != nil {
		return err
	}
	manager := installers.Manager
	manager.VendorDir = filepath.Join(cp.dir, "vendor")
	switch {
	case cp.preferSource:
		manager.PreferredInstall = "source"
	case cp.preferDist:
		manager.PreferredInstall = "dist"
	}
	unlock, err := installers.Store.Shared(cp.c.Ctx)
	if err != nil {
		return err
	}
	defer func() { _ = unlock() }()
	io := cp.c.IO
	// Place writes a new folder: the empty one comes back if the fetch fails, as Composer leaves it.
	if err := os.Remove(cp.dir); err != nil {
		return err
	}
	previous := io.View
	quiet := &quietView{}
	if cp.view != nil {
		io.View = quiet
	}
	err = manager.Place(pkg, cp.dir)
	io.View = previous
	if err != nil && !fsutil.Exists(cp.dir) {
		_ = os.MkdirAll(cp.dir, 0o777) // #nosec G301 -- Composer's mode; the umask applies.
	}
	if cp.view == nil {
		return err
	}
	for _, card := range quiet.cards {
		io.Notify(ui.Normal, ui.Notice{Card: card})
	}
	if err != nil {
		return err
	}
	step := "Downloaded " + packages.PrettyString(pkg)
	data := pkg.Data()
	switch {
	case phpjson.Deref(data.InstallationSource) == "source":
		step = "Cloned " + packages.PrettyString(pkg)
		if ref := phpjson.Deref(data.SourceReference); len(ref) >= 7 {
			step += " (" + ref[:7] + ")"
		}
	case phpjson.Deref(data.DistType) == "path":
		step = "Copied " + packages.PrettyString(pkg)
	}
	cp.view.Step(step)
	return nil
}

// install is the rest of installProject, run in the project folder: the composer.json edits, the
// post-root-package-install event, the dependencies, the VCS history and post-create-project-cmd.
func (cp *projectCreator) install(oldCwd string, fromVCS bool) error {
	c, in, io := cp.c, cp.c.Input, cp.c.IO
	defer func() { _ = c.Env.Chdir(oldCwd) }()
	if err := cp.editManifest(); err != nil {
		return err
	}
	facts := c.platformProbe()
	p, err := c.loadProject("create-project", false, facts)
	if err != nil {
		return err
	}
	devMode := !in.OptionBool("no-dev")
	noInstall := in.OptionBool("no-install")
	if noInstall {
		// Without an install there is no summary: the scripts' lines print as they come.
		cp.dropView()
	}
	if err := p.DispatchScript("post-root-package-install", devMode); err != nil {
		return err
	}
	if !noInstall {
		opts, err := installOptions(c, p)
		if err != nil {
			return err
		}
		opts.PreferSource, opts.PreferDist, err = preferredInstall(p.Config, in)
		if err != nil {
			return err
		}
		code := 0
		if p.IsLocked() {
			code, err = p.Install(opts)
		} else {
			code, err = p.Update(opts, project.UpdateOptions{Install: true})
		}
		if blocked := (*project.PluginBlockedError)(nil); errors.As(err, &blocked) && !cp.drawn {
			// The card already says how to allow it; piped output adds Composer's two hint lines.
			ui.Report(io, ui.Normal, ui.Notice{Composer: "<error>Hint: To allow running the config command recommended below before dependencies are installed, run create-project with --no-install.</error>"})
			ui.Report(io, ui.Normal, ui.Notice{Composer: "<error>You can then cd into " + getwd(c.Env) + ", configure allow-plugins, and finally run a composer install to complete the process.</error>"})
		}
		if err != nil {
			return err
		}
		if code != 0 {
			return &ExitError{Code: code}
		}
	}
	hasVCS, err := cp.removeVCS(fromVCS)
	if err != nil {
		return err
	}
	if !hasVCS {
		if err := cp.pinSelfVersion(p); err != nil {
			return err
		}
	}
	if err := p.DispatchScript("post-create-project-cmd", devMode); err != nil {
		return err
	}
	cp.closeView(false)
	if cp.drawn && cp.root != nil {
		cp.created(noInstall)
	}
	return nil
}

// openView starts drawing the run as a dependency command, under the header already printed.
func (cp *projectCreator) openView() {
	c := cp.c
	cp.view = ui.NewCommandView(c.IO, "create-project")
	if c.IO.Terminal && !c.Input.OptionBool("no-progress") {
		cp.view.StartLive(c.Ctx)
	}
	c.IO.View = cp.view
}

// dropView stops the view without a summary line.
func (cp *projectCreator) dropView() {
	if cp.view == nil {
		return
	}
	cp.view.Close(true)
	cp.c.IO.View = nil
	cp.view = nil
}

// closeView ends the drawn install, with its summary unless it failed.
func (cp *projectCreator) closeView(failed bool) {
	if cp.view == nil {
		return
	}
	cp.view.Close(failed)
	cp.c.IO.View = nil
	cp.view = nil
}

// editManifest adds the --repository entries with --add-repository and the --require packages to
// composer.json. A composer.lock no longer matches it then, so it is removed and the install updates.
func (cp *projectCreator) editManifest() error {
	c, in := cp.c, cp.c.Input
	given := givenRepositories(in)
	addRepositories := len(given) > 0 && in.OptionBool("add-repository")
	required := inputList(in.Option("require"))
	if !addRepositories && len(required) == 0 {
		return nil
	}
	file, err := composerconfig.ComposerFile(composerconfig.Env(c.Env.Getenv))
	if err != nil {
		return err
	}
	file = inDirectory(getwd(c.Env), file)
	source := jsonfile.NewConfigSource(jsonfile.New(file), false)
	if addRepositories {
		p, err := c.openProject("create-project", file, false, nil)
		if err != nil {
			return err
		}
		taken := map[string]bool{}
		for _, key := range p.Config.Repositories().Keys() {
			taken[key.String()] = true
		}
		for index, repo := range given {
			repoConfig, err := repository.ConfigFromString(repo, true)
			if err != nil {
				return err
			}
			if disablesPackagist(repoConfig) {
				if err := source.AddRepository("packagist.org", false, false); err != nil {
					return err
				}
				continue
			}
			// RepositoryFactory::generateRepositoryName: the url without its scheme, or the index.
			name := phpjson.ToString(index)
			if url, ok := phpjson.Path(repoConfig, "url").(string); ok {
				name = schemePrefix.ReplaceAllString(url, "")
			}
			for taken[name] {
				name += "2"
			}
			taken[name] = true
			if err := source.AddRepository(name, repoConfig, false); err != nil {
				return err
			}
		}
	}
	for _, pair := range required {
		name, constraint, found := strings.Cut(pair, ":")
		if !found {
			constraint = "*"
		} else if i := strings.Index(constraint, ":"); i >= 0 {
			// explode(':') keeps only the part before a second colon.
			constraint = constraint[:i]
		}
		if err := source.AddLink("require", name, constraint); err != nil {
			return err
		}
	}
	// The package shipped composer.lock, so the project keeps one once the update writes it again.
	lockFile := filepath.Join(filepath.Dir(file), "composer.lock")
	if !fsutil.Exists(lockFile) {
		return nil
	}
	if err := picoconfig.RecordComposerLock(filepath.Dir(file), true); err != nil {
		return err
	}
	return os.Remove(lockFile)
}

var schemePrefix = lazyregexp.New(`(?i)^https?://`)

// removeVCS deletes the VCS folders of a project installed from source, unless --keep-vcs keeps them or
// the person answers no. It reports whether the project still has its history.
func (cp *projectCreator) removeVCS(fromVCS bool) (bool, error) {
	c, in, io := cp.c, cp.c.Input, cp.c.IO
	if in.OptionBool("keep-vcs") || !fromVCS {
		return fromVCS, nil
	}
	if !in.OptionBool("remove-vcs") && io.Interactive {
		// The question waits under the install's summary.
		cp.closeView(false)
		folder := filepath.Join(cp.shownDir(), ".git")
		remove, err := io.Confirm(c.Ctx, ui.Question{
			Composer: "<info>Do you want to remove the existing VCS (.git, .svn..) history?</info> [<comment>y,n</comment>]? ",
			Title:    "Remove the VCS history?",
			Body:     ui.Escape(folder + " still points at " + cp.root.PrettyName() + ". Removing it lets you start your own history."),
			Choices:  []ui.Choice{{Key: "y", Label: "Yes", Note: "delete " + ui.Escape(folder)}, {Key: "n", Label: "No", Note: "keep it"}},
		}, true)
		if err != nil {
			return true, err
		}
		if !remove {
			return true, nil
		}
	}
	dir := getwd(c.Env)
	entries, err := os.ReadDir(dir)
	if err == nil {
		for _, entry := range entries {
			if !entry.IsDir() || !slices.Contains(vcsFolders, entry.Name()) {
				continue
			}
			if err = os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
				err = errors.New("Could not remove " + filepath.Join(dir, entry.Name()))
				break
			}
		}
	}
	if err != nil {
		ui.Report(io, ui.Normal, ui.Failure("<error>An error occurred while removing the VCS metadata: "+err.Error()+"</error>",
			"The VCS history was not removed", ui.Escape(err.Error())))
	}
	return false, nil
}

// pinSelfVersion writes the package's version in place of self.version constraints, which have no
// version to follow once the VCS metadata is gone.
func (cp *projectCreator) pinSelfVersion(p *project.Project) error {
	source := jsonfile.NewConfigSource(jsonfile.New(p.Paths.Composer), false)
	for _, kind := range []struct{ links, key string }{
		{packages.Require, "require"}, {packages.Conflict, "conflict"}, {packages.Provide, "provide"},
		{packages.Replace, "replace"}, {packages.DevRequire, "require-dev"},
	} {
		for _, link := range p.Root.Links(kind.links) {
			if link.PrettyConstraint == "self.version" {
				if err := source.AddLink(kind.key, link.Target, p.Root.PrettyVersion()); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// created draws the closing card: where the project is and what to run next.
func (cp *projectCreator) created(noInstall bool) {
	io := cp.c.IO
	shown := cp.shownDir()
	card := ui.Card{Tone: ui.ToneSuccess, Title: "Created " + ui.Escape(shown), Try: []string{ui.Escape("cd " + shown)}}
	ready := packages.PrettyString(cp.root) + " is ready in " + tildePath(cp.c.Env, cp.dir) + "."
	converted := fsutil.Exists(filepath.Join(cp.dir, manifestname.DefaultYAML))
	switch {
	case noInstall:
		card.Body = []string{"Dependencies are not installed yet (--no-install)."}
		card.Try = append(card.Try, "pico install")
	case converted:
		card.Body = []string{ui.Escape(ready)}
	default:
		card.Body = []string{ui.Escape(ready + " It uses " + ui.ManifestName() + "; pico init converts it to pico.yaml.")}
		card.Try = append(card.Try, "pico init")
	}
	io.Notify(ui.Normal, ui.Notice{Card: card})
}

// tildePath writes the user's home directory as ~ at the start of path.
func tildePath(env *Env, path string) string {
	home, _ := env.Getenv("HOME")
	home = strings.TrimRight(home, "/")
	if home == "" {
		return path
	}
	if rel, err := filepath.Rel(home, path); err == nil && filepath.IsLocal(rel) {
		return filepath.Join("~", rel)
	}
	if path == home {
		return "~"
	}
	return path
}
