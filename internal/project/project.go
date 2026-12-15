// Package project builds what Composer's Factory::createComposer builds for a project: its root package,
// repositories, lock files, installed repository and installers, wired to Pico's store.
package project

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/WendellAdriel/pico/internal/binary"
	"github.com/WendellAdriel/pico/internal/cache"
	"github.com/WendellAdriel/pico/internal/classmap"
	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/download"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/install"
	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/manifestname"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/script"
	"github.com/WendellAdriel/pico/internal/store"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/vcs"
)

// Options are what loading a project needs from the running command.
type Options struct {
	Ctx     context.Context
	IO      *ui.IO
	Getenv  func(string) (string, bool)
	Environ []string
	// Command names the running command in the User-Agent.
	Command string
	// Frozen loads the lock files without importing or accepting a stale lock (decision 0002).
	Frozen bool
	// PlatformFacts waits for a probe started early with StartPlatformProbe. Nil probes when needed.
	PlatformFacts func() (*platform.Facts, error)
	// DetachNotifications hands notify-on-install's POSTs to another process; nil sends them in this one.
	DetachNotifications func([]install.Notification) bool
	// ScriptRun is how the root package's scripts run.
	ScriptRun ScriptOptions
	// GlobalProject loads the COMPOSER_HOME project, whose plugins load too; nil leaves them out.
	GlobalProject func() (*composerconfig.Project, error)
	// Global is set when this project is the COMPOSER_HOME project.
	Global bool
	// HostDir is the bridge host's working directory when it is not the project's: the user's directory
	// for the global project loaded outside any project, as Composer never changes into COMPOSER_HOME.
	HostDir string
	// Host is the command's bridge host, shared by the projects a command loads; nil gives each its own.
	Host *script.Host
	// Partial loads the project as Factory::createComposer does without fullLoad: an unset version is 1.0.0.
	Partial bool
	// OpenProject loads another composer.json, for a plugin's Factory call. CreateConfig is Factory::createConfig.
	OpenProject  func(file, cwd string, full bool) (*Project, error)
	CreateConfig func(cwd string) (*composerconfig.Config, error)
}

// composer is the trimmed COMPOSER value, which decides whether a YAML manifest generates composer.json.
func (o Options) composer() string {
	if o.Getenv == nil {
		return ""
	}
	value, _ := o.Getenv("COMPOSER")
	return manifestname.Trim(value)
}

// Project is a loaded project, ready for the installer.
type Project struct {
	Options
	// Dir is the absolute project directory, where composer.json lives.
	Dir      string
	Config   *composerconfig.Config
	Manifest *phpjson.Array
	Root     packages.Interface
	Paths    lock.Paths
	Lock     *lock.Loaded
	Repos    *repository.Manager
	Local    *repository.InstalledFilesystem
	HTTP     *transport.Downloader
	// VendorDir is the absolute vendor-dir.
	VendorDir string

	// rebuiltComposerLock is the composer.lock an install rebuilt from pico.lock, written once it succeeds.
	rebuiltComposerLock []byte
	// locker is the last run's Locker, which holds the lock it resolved, even in a dry run, in lockData.
	locker   *lock.Locker
	lockData *lockFile
	// rootVersion is the version Go guessed for the root package, nil when it did not guess one.
	rootVersion *packages.VersionData
	// pluginLock is the lock plugins read, rebuilt from pico.lock once; quiet mutes warn meanwhile.
	pluginLock *phpjson.Array
	quiet      bool
	// resolved is set once an update's solution passed Pico's checks, so a later failure is in the install.
	resolved bool
	// updated names the packages the last resolved lock installs or updates.
	updated []string
	// autoloadMemo is the cache the last autoload dump used.
	autoloadMemo *classmap.Cache
	// scripts and scriptHost are the event dispatcher and its PHP host, created when first needed.
	scripts    *script.Dispatcher
	scriptHost *script.Host
	// heldLock is the project lock file while this run holds it.
	heldLock string
	// heldAudit draws the audit report a run with HoldAudit kept.
	heldAudit func()

	// pluginRun is how this command loads plugins, set by LoadPlugins.
	pluginRun *PluginOptions
	// pluginCommands are the commands the loaded plugins provide.
	pluginCommands []script.PluginCommand
	// custom runs the package types plugins' installers support.
	custom *customInstaller
	// pluginInstallers are the classes of installers plugins added.
	pluginInstallers []string
	// installersChanged counts changes to pluginInstallers.
	installersChanged int
	// localRules and globalRules are the parsed allow-plugins rules, once read.
	localRules, globalRules             *allowRules
	localRulesParsed, globalRulesParsed bool
	// downloadEvents serializes the download events of parallel downloads.
	downloadEvents sync.Mutex
}

// Load builds the project from its loaded configuration, reading the lock files without writing them.
func Load(loaded *composerconfig.Project, opts Options) (*Project, error) {
	file, err := filepath.Abs(loaded.File)
	if err != nil {
		return nil, err
	}
	p := &Project{Options: opts, Dir: filepath.Dir(file), Config: loaded.Config, Manifest: loaded.Root, Paths: lock.ProjectPaths(file, opts.composer())}
	p.Paths.ComposerLockName = lock.LockFile(loaded.File)
	if p.Lock, err = lock.Load(p.Paths, opts.Frozen); err != nil {
		return nil, err
	}
	if p.VendorDir, err = p.setting("vendor-dir"); err != nil {
		return nil, err
	}
	p.Local = repository.NewInstalledFilesystem(p.VendorDir + "/composer/installed.json")
	if err := p.createHTTP(); err != nil {
		return nil, err
	}
	p.Repos = repository.NewManager(opts.Ctx, transport.TerminalIO{IO: opts.IO}, p.Config, p.HTTP, opts.Environ)
	p.Repos.SetLocalRepository(p.Local)
	if p.Root, err = p.loadRoot(); err != nil {
		return nil, err
	}
	// RootPackageLoader adds the repositories composer.json and the config list to the manager.
	repos, err := repository.DefaultRepos(p.Repos)
	if err != nil {
		return nil, err
	}
	requiredBranches := packages.RequiredBranches(p.Root)
	for _, repo := range repos {
		vcsRepo := repo.Repo
		if filter, ok := vcsRepo.(*repository.Filter); ok {
			vcsRepo = filter.Repository()
		}
		if v, ok := vcsRepo.(*repository.VCS); ok {
			v.RootRequiredBranches = requiredBranches
		}
		p.Repos.AddRepository(repo.Repo)
	}
	p.Local.RootPackage = p.Root
	p.Local.RestoreHeaders, p.Local.RemoveRestorableHeaders = p.Repos.RestoreHTTPHeaders, p.Repos.RemoveRestorableHTTPHeaders
	if !p.lockEnabled() && fsutil.Exists(p.Paths.ComposerLock) {
		p.warn(ui.Warning("<warning>"+lock.ProjectPaths(loaded.File, opts.composer()).ComposerLock+` is present but ignored as the "lock" config option is disabled.</warning>`,
			"Lock file ignored", ui.Escape(lock.ProjectPaths(loaded.File, opts.composer()).ComposerLock+" exists, but the lock setting is off.")))
	}
	return p, nil
}

// lockEnabled is the lock setting, which makes Composer read and write composer.lock.
func (p *Project) lockEnabled() bool {
	value, _ := p.Config.Get("lock", 0)
	return phpjson.Truthy(value)
}

// setting reads a config value as a string, with paths made absolute as Config::get does.
func (p *Project) setting(key string) (string, error) {
	value, err := p.Config.Get(key, 0)
	return phpjson.ToString(value), err
}

func (p *Project) createHTTP() (err error) {
	p.HTTP, err = NewHTTP(p.Config, p.IO, p.Getenv, p.Command)
	return err
}

// NewHTTP is the Downloader a command uses with this configuration: its settings, credentials and proxies.
// command names the command in the User-Agent.
func NewHTTP(config *composerconfig.Config, out *ui.IO, getenv func(string) (string, bool), command string) (*transport.Downloader, error) {
	settings, err := transport.SettingsFrom(config, getenv)
	if err != nil {
		return nil, err
	}
	settings.UserAgent = transport.UserAgent(transport.UserAgentInfo{Command: command})
	terminal := transport.TerminalIO{IO: out}
	creds, err := composerconfig.LoadAuthentications(config, out)
	if err != nil {
		return nil, err
	}
	env := func(name string) string {
		value, _ := getenv(name)
		return value
	}
	return transport.New(settings, transport.NewAuth(config, terminal, creds), terminal, transport.NewProxies(env))
}

func (p *Project) loadRoot() (packages.Interface, error) {
	guesser := packages.Guesser{Environ: p.Environ, Warn: p.warn}
	loader := packages.RootLoader{
		Env: composerconfig.Env(p.Getenv), Dir: p.Dir, Warn: p.warn, Repositories: p.Config.Repositories(),
		Guess: func(config *phpjson.Array, dir string) (*packages.VersionData, error) {
			guessed, err := guesser.Guess(p.Ctx, config, dir)
			p.rootVersion = guessed
			return guessed, err
		},
	}
	manifest := p.Manifest
	if p.Partial && !manifest.Isset("version") {
		manifest = manifest.Clone()
		manifest.SetString("version", "1.0.0")
	}
	return loader.Load(manifest)
}

func (p *Project) warn(n ui.Notice) {
	if p.quiet {
		return
	}
	p.IO.Notify(ui.Normal, n)
}

// Installers are the installation manager and the shared store it installs dists from.
type Installers struct {
	Manager *install.Manager
	Store   *store.Store
}

// CreateInstallers opens the store and builds the installation manager for this project's settings.
func (p *Project) CreateInstallers() (*Installers, error) {
	storeDir, err := store.DefaultDir(p.Getenv)
	if err != nil {
		return nil, err
	}
	s, err := store.Open(storeDir)
	if err != nil {
		return nil, err
	}
	binDir, err := p.setting("bin-dir")
	if err != nil {
		return nil, err
	}
	binCompat, err := p.setting("bin-compat")
	if err != nil {
		return nil, err
	}
	preferred, err := p.Config.Get("preferred-install", 0)
	if err != nil {
		return nil, err
	}
	files, err := p.filesCache()
	if err != nil {
		return nil, err
	}
	// FileDownloader's constructor: on about one run in 51, the files cache drops what is past its limits.
	filesTTL, _ := p.Config.Get("cache-files-ttl", 0)
	maxSize, _ := p.Config.Get("cache-files-maxsize", 0)
	collectGarbage(files, p.IO, time.Duration(phpjson.ToInt(filesTTL))*time.Second, int64(phpjson.ToInt(maxSize)), p.Getenv)
	mode, err := storeMode(p.Getenv)
	if err != nil {
		return nil, err
	}
	m := &install.Manager{
		Ctx: p.Ctx, IO: p.IO, VendorDir: p.VendorDir, Cwd: p.Dir, Getenv: p.Getenv,
		Binaries:         &binary.Installer{IO: p.IO, BinDir: binDir, BinCompat: binCompat, VendorDir: p.VendorDir},
		PreferredInstall: preferred,
		Store:            s,
		Dists:            &download.Downloader{HTTP: p.HTTP, Cache: files, Out: p.IO, GitHubDomains: p.domains("github-domains"), GitLabDomains: p.domains("gitlab-domains")},
		Workers:          runtime.NumCPU(),
		Mode:             mode,
		Git:              vcs.NewGitDownloader(p.Ctx, p.Repos.VCSEnv()),
		Sources: map[string]vcs.SourceDownloader{"svn": vcs.NewSvnDownloader(p.Repos.VCSEnv()), "hg": vcs.NewHgDownloader(p.Repos.VCSEnv()),
			"fossil": vcs.NewFossilDownloader(p.Repos.VCSEnv()), "perforce": vcs.NewPerforceDownloader(p.Repos.VCSEnv())},
	}
	if p.pluginRun != nil && !p.pluginRun.Disabled {
		m.Dists.PreFileDownload, m.Dists.PostFileDownload = p.preFileDownload, p.postFileDownload
		m.Custom = p.customInstallerFor()
	}
	return &Installers{Manager: m, Store: s}, nil
}

// collectGarbage is FileDownloader's files-cache GC, replaced in tests to stand in for a winning roll.
var collectGarbage = download.CollectGarbage

// storeMode reads PICO_STORE_MODE: unset or empty for a clone where the filesystem can make one and a
// hardlink otherwise (decision 0013), "copy" for private copies or clones (decision 0005), or "hardlink" to
// always link. docs/configuration.md lists the risks of links.
func storeMode(getenv func(string) (string, bool)) (store.Mode, error) {
	value, _ := getenv("PICO_STORE_MODE")
	switch value {
	case "":
		return "", nil
	case "copy":
		return store.CloneOrCopy(), nil
	case "hardlink":
		return store.Hardlink, nil
	}
	return "", fmt.Errorf("PICO_STORE_MODE must be copy or hardlink, got %q", value)
}

// filesCache is the cache-files-dir cache Composer's Factory creates, or nil when its TTL is not positive.
func (p *Project) filesCache() (*cache.Cache, error) {
	ttl, err := p.Config.Get("cache-files-ttl", 0)
	if err != nil || phpjson.ToInt(ttl) <= 0 {
		return nil, err
	}
	dir, err := p.setting("cache-files-dir")
	if err != nil {
		return nil, err
	}
	readOnly, err := p.Config.Get("cache-read-only", 0)
	if err != nil {
		return nil, err
	}
	return cache.New(p.IO, dir, "a-z0-9_./", phpjson.Truthy(readOnly)), nil
}

func (p *Project) domains(key string) []string {
	value, _ := p.Config.Get(key, 0)
	list, _ := value.(*phpjson.Array)
	var domains []string
	for _, domain := range list.Values() {
		domains = append(domains, phpjson.ToString(domain))
	}
	return domains
}
