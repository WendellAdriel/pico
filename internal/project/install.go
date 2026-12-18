package project

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/WendellAdriel/pico/internal/autoload"
	"github.com/WendellAdriel/pico/internal/classmap"
	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/install"
	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/patches"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/policy"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/script"
	"github.com/WendellAdriel/pico/internal/store"
	"github.com/WendellAdriel/pico/internal/ui"
)

// InstallOptions are the install command's switches, as InstallCommand passes them to the Installer.
type InstallOptions struct {
	DevMode, DryRun, DownloadOnly, Verbose bool
	// PreferSource and PreferDist are --prefer-source and --prefer-dist, or the preferred-install setting.
	PreferSource, PreferDist bool
	DumpAutoloader           bool
	Optimize, Authoritative  bool
	StrictPsr                bool
	Apcu                     bool
	ApcuPrefix               *string
	PlatformFilter           platform.Filter
	NoPlugins, NoScripts     bool
	// NoBlocking turns off every policy's blocking, NoCooldown the cooldown policy's alone.
	NoBlocking, NoCooldown bool
	// Audit audits the packages the run leaves, in AuditFormat. ErrorOnAudit makes a failed audit
	// fail the run, as install --audit does.
	Audit, ErrorOnAudit bool
	AuditFormat         string
	// HoldAudit keeps a drawn audit report for DrawHeldAudit, so a command can show its own steps first.
	HoldAudit bool
	// Offline installs only from what this machine has and fails before changing anything otherwise.
	Offline bool
	// Plugin holds the settings of an install a plugin started, or is nil.
	Plugin *PluginInstall
}

// runScripts is the installer's own switch, which only a plugin's install turns off.
func (o InstallOptions) runScripts() bool { return o.Plugin == nil || o.Plugin.RunScripts }

// config is the Config the installer reads: the project's, or the one a plugin gave its install.
func (o InstallOptions) config(p *Project) *composerconfig.Config {
	if o.Plugin != nil && o.Plugin.Config != nil {
		return o.Plugin.Config
	}
	return p.Config
}

// UpdateOptions are the update command's switches that install does not have.
type UpdateOptions struct {
	// Install is false for --no-install, which only writes the lock files.
	Install bool
	// AllowList names the packages a partial update may change; nil updates everything.
	AllowList []string
	// AllowTransitive is one of resolve.UpdateOnlyListed and its siblings.
	AllowTransitive      int
	UpdateMirrors        bool
	PreferStable         bool
	PreferLowest         bool
	MinimalChanges       bool
	TemporaryConstraints []resolve.Requirement
}

// Install runs Installer::run from the lock, then publishes what this run learned: pico.lock after an
// import or with new integrity values, and the store index. It returns the exit code. An install that
// would change nothing replays the last one's output instead (replayInstall).
func (p *Project) Install(o InstallOptions) (int, error) {
	return p.run("install", o, nil)
}

// Update runs Installer::run in update mode: it resolves the requirements, writes both lock files and
// installs the result unless u.Install is off. It returns the exit code.
func (p *Project) Update(o InstallOptions, u UpdateOptions) (int, error) {
	return p.run("update", o, &u)
}

func (p *Project) run(command string, o InstallOptions, u *UpdateOptions) (int, error) {
	events, err := p.events()
	if err != nil {
		return 0, err
	}
	events.d.RunScripts = !o.NoScripts && !p.ScriptRun.NoScripts
	installers, err := p.CreateInstallers()
	if err != nil {
		return 0, err
	}

	unlockStore, err := installers.Store.Shared(p.Ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = unlockStore() }()

	var inputs string
	// A replay would skip the scripts and the audit, and knows nothing of a plugin's settings, so such
	// installs always run in full.
	if u == nil && !events.listening(installEvents) && !o.Audit && o.Plugin == nil {
		if inputs, err = p.installInputs(o); err != nil {
			return 0, err
		}
	}
	if replayed, err := p.replay(installers, inputs); replayed || err != nil {
		return 0, err
	}
	// A run that fails partway must not leave a record of the state before it.
	_ = os.Remove(p.installRecordPath(installers))
	rec := &recorder{}
	if inputs != "" {
		defer rec.record(p.IO)()
	}

	executor := &lockedExecutor{p: p, m: installers.Manager, noPlugins: o.NoPlugins}
	defer executor.release()
	installer, err := p.newInstaller(executor, o, u)
	if err != nil {
		return 0, err
	}
	// --no-scripts only leaves the events without listeners, as Composer's installer still dispatches them.
	installer.Events, installer.RunScripts = events, o.runScripts()
	if installer.RunScripts {
		installers.Manager.Events = events
	}
	if !o.NoPlugins {
		installers.Manager.Plugins = p.pluginInstallerFor(o.Plugin != nil && o.Plugin.PluginsDisabled)
	}
	installer.Finish = func() error { return p.publishInstall(installers, installer.WriteLock) }
	if !o.NoPlugins && p.scriptHost != nil {
		if err := p.scriptHost.BeginInstall(p.scripts, p.installerSettings(o, u)); err != nil {
			return 0, err
		}
		p.scriptHost.Outside = p.outsideSteps(executor, o.DevMode)
		defer func() {
			p.scriptHost.Outside = nil
			_ = p.scriptHost.EndInstall(p.scripts)
		}()
	}
	code, err := installer.Run()
	if err != nil || code != 0 || o.DryRun || o.DownloadOnly {
		return code, err
	}
	if u != nil && !u.Install || o.Plugin != nil {
		return 0, nil
	}
	// Without a record, the next install only runs in full.
	_ = p.saveInstallRecord(installers, installer, inputs, rec)
	return 0, nil
}

// replay runs replayInstall under the project lock, so no other install changes vendor/ meanwhile.
func (p *Project) replay(installers *Installers, inputs string) (bool, error) {
	if inputs == "" || !fsutil.Exists(p.installRecordPath(installers)) {
		return false, nil
	}
	unlock, err := p.lockProject()
	if err != nil {
		return false, err
	}
	defer func() { _ = unlock() }()
	return p.replayInstall(installers, inputs), nil
}

func (p *Project) newInstaller(executor *lockedExecutor, o InstallOptions, u *UpdateOptions) (*resolve.Installer, error) {
	m := executor.m
	composerJSON, err := os.ReadFile(p.Paths.Composer)
	if err != nil {
		return nil, err
	}
	config, err := p.installerConfig(o)
	if err != nil {
		return nil, err
	}
	m.Integrity, m.Offline = p.lockIntegrity(), o.Offline
	file := &lockFile{p: p, data: p.Lock.ComposerData}
	locker, err := lock.NewLocker(file, composerJSON)
	if err != nil {
		return nil, err
	}
	locker.Warn = func(n ui.Notice) { p.IO.Notify(ui.Normal, n) }
	locker.RemoveRestorableHeaders = p.Repos.RemoveRestorableHTTPHeaders
	p.locker, p.lockData = locker, file
	if p.Lock.Source != lock.NeedsUpdate && file.data == nil {
		rebuild := u == nil && p.Lock.ComposerLockMissing && !p.Frozen && !o.DryRun && !o.DownloadOnly
		if file.data, err = p.lockDataFromPicoLock(m, locker, rebuild, o.DevMode, config.Platform); err != nil {
			return nil, err
		}
	}
	m.DownloadOnly = o.DownloadOnly
	if o.PreferSource {
		m.PreferredInstall = "source"
	} else if o.PreferDist {
		m.PreferredInstall = "dist"
	}

	i := resolve.NewInstaller(p.IO, config, p.Root, p.Repos.Repositories(), locker, p.Local, executor)
	i.Verbosity = p.IO.Verbosity
	i.PolicyDownloader, i.PolicyContext = p.HTTP, p.Ctx
	i.Environment = resolve.Environment{}
	// The hint asks StaticPHP's index, so only a drawn card at normal verbosity gets it: piped and
	// verbose output stay Composer's, with no requests of their own.
	if p.IO.DrawsCards() && p.IO.Verbosity <= ui.Normal {
		i.Environment.SetHint = p.phpSetHint
	}
	if i.PlatformFacts, err = p.platformFacts(); err != nil {
		return nil, err
	}
	i.DevMode, i.DryRun, i.DownloadOnly, i.Verbose = o.DevMode, o.DryRun, o.DownloadOnly, o.Verbose
	i.DumpAutoloader = o.DumpAutoloader
	i.OptimizeAutoloader = o.Optimize || o.Authoritative
	i.StrictPsrAutoloader = o.StrictPsr
	i.PlatformFilter = o.PlatformFilter
	if u != nil {
		i.Update, i.Install, i.UpdateMirrors = true, u.Install, u.UpdateMirrors
		i.SetUpdateAllowList(u.AllowList)
		i.UpdateAllowTransitiveDependencies = u.AllowTransitive
		i.PreferStable, i.PreferLowest, i.MinimalUpdate = u.PreferStable, u.PreferLowest, u.MinimalChanges
		i.TemporaryConstraints = u.TemporaryConstraints
	}
	if plugin := o.Plugin; plugin != nil {
		i.WriteLock, i.ExecuteOperations = plugin.WriteLock, plugin.ExecuteOperations
		i.IgnoredTypes, i.AllowedTypes = plugin.IgnoredTypes, plugin.AllowedTypes
		i.TemporaryConstraints, i.AdditionalFixedRepository = plugin.TemporaryConstraints, plugin.AdditionalFixedRepository
	}
	// A lock this run resolves is checked before it is written.
	i.CheckSolution = func(transaction *resolve.LockTransaction) error {
		p.resolved = true
		p.updated = nil
		for _, op := range transaction.Operations() {
			switch op := op.(type) {
			case resolve.InstallOperation:
				p.updated = append(p.updated, op.Package.Name())
			case resolve.UpdateOperation:
				p.updated = append(p.updated, op.Target.Name())
			}
		}
		return nil
	}
	// Classes are parsed as each archive is unpacked, so the dump finds most of them ready.
	parsed := classmap.NewParsed()
	if o.DumpAutoloader && m.Dists != nil {
		m.Dists.Inspect = parsed
	}
	cache := func() *classmap.Cache { return p.autoloadCache(m.Store) }
	if o.DumpAutoloader {
		cache = p.openAutoloadCache(m.Store, parsed)
	}
	if !o.NoPlugins {
		i.PrePoolCreate = p.prePoolCreate
	}
	i.DumpAutoload = func() (bool, error) { return p.dumpAutoload(m, locker, o, parsed, cache()) }
	i.EnsureBinaries = func() error { return p.ensureBinaries(m) }
	if o.Audit {
		i.ErrorOnAudit = o.ErrorOnAudit
		i.Audit = func(pkgs []packages.Interface, _ string) (int, error) {
			result, err := p.Audit(pkgs, config.Policy, o.AuditFormat)
			if err != nil {
				return 0, err
			}
			return result.Status, p.writeAudit(result, o.AuditFormat, o.HoldAudit)
		}
	}
	if p.scriptHost != nil && !o.NoPlugins {
		i.Switches = func() (resolve.Switches, error) { return p.scriptHost.InstallSwitches(p.scripts) }
	}
	if notify, err := o.config(p).Get("notify-on-install", 0); err != nil {
		return nil, err
	} else if phpjson.Truthy(notify) && o.Offline {
		p.IO.WriteErrorAt(ui.Verbose, "Skipping notify-on-install: the install is offline")
	} else if phpjson.Truthy(notify) {
		i.NotifyInstalls = m.NotifyInstalls
		// At -vvv the requests print as Composer prints them, which a detached sender cannot do.
		if p.IO.Verbosity < ui.Debug {
			m.Detach = p.DetachNotifications
		}
	}
	return i, nil
}

// outsideSteps performs the file work of an installer a plugin calls apart from the operations, as
// composer-patches 1.x removes a package to patch it again. Pico supports removals only.
func (p *Project) outsideSteps(e *lockedExecutor, devMode bool) script.FileSteps {
	return func(step script.FileStep) error {
		switch step.Step {
		case "download", "prepare", "cleanup", "removeBinaries":
			// Removing the package removes its binaries too.
			return nil
		case "remove":
		default:
			return fmt.Errorf("a plugin asked Pico to %s files outside an install, which Pico cannot do", step.Step)
		}
		installed, err := repository.CanonicalPackages(p.Local)
		if err != nil {
			return err
		}
		pkg, err := findDumped(step.Package, installed, "which is not installed")
		if err != nil {
			return err
		}
		return e.Uninstall(pkg, devMode)
	}
}

// checkOffline fails an offline install before it takes the project lock, which creates vendor/, when
// a package or patch it needs is not on this machine.
func (e *lockedExecutor) checkOffline(operations []resolve.Operation, devMode bool) error {
	missing := e.m.MissingInputs(operations)
	if !e.noPlugins && !e.m.DownloadOnly {
		// Checking only: patches.lock.json is written by the preparation that follows a passed check.
		plan, names, err := e.patchPlan(devMode, true)
		if err != nil {
			return err
		}
		for _, patch := range plan.Missing(names) {
			missing = append(missing, install.MissingInput{Name: patch.Package, Patch: true, Reason: path.Base(patch.URL) + " not cached"})
		}
	}
	if len(missing) == 0 {
		return nil
	}
	dev := map[string]bool{}
	for _, locked := range e.p.Lock.Lock.Packages {
		dev[locked.Name] = locked.Dev
	}
	for i := range missing {
		missing[i].Dev = dev[missing[i].Name] && !missing[i].Patch
	}
	return &install.OfflineError{Missing: missing}
}

// prefetchPatches puts the remote patches of a frozen prefetch in the patches cache, so a later offline
// install finds them. Plain --download-only does not, as Composer's does not.
func (e *lockedExecutor) prefetchPatches(devMode bool) error {
	plan, names, err := e.patchPlan(devMode, false)
	if err != nil {
		return err
	}
	return plan.Prefetch(names)
}

// patchPlan prepares the patches of the packages the lock installs, nil when the project has none.
// With check set, patches.lock.json is never written.
func (e *lockedExecutor) patchPlan(devMode, check bool) (*patches.Plan, []string, error) {
	locked, err := e.p.locker.LockedRepository(devMode)
	if err != nil {
		return nil, nil, err
	}
	installed, err := locked.Packages()
	if err != nil {
		return nil, nil, err
	}
	if err := e.p.preparePatches(e.m, installed, check); err != nil {
		return nil, nil, err
	}
	plan, _ := e.m.Patches.(*patches.Plan)
	names := make([]string, len(installed))
	for i, pkg := range installed {
		names[i] = pkg.Name()
	}
	return plan, names, nil
}

// lockedExecutor takes the project lock when operations start and holds it until the install ends, so
// vendor/ is only created once there is something to execute.
type lockedExecutor struct {
	p      *Project
	m      *install.Manager
	unlock store.Unlock
	// noPlugins skips patching, which is the composer-patches plugin's work.
	noPlugins bool
}

func (e *lockedExecutor) Execute(local resolve.LocalRepository, operations []resolve.Operation, devMode bool) error {
	if e.m.Offline {
		if err := e.checkOffline(operations, devMode); err != nil {
			return err
		}
	}
	if e.m.DownloadOnly && e.p.Frozen && !e.noPlugins {
		if err := e.prefetchPatches(devMode); err != nil {
			return err
		}
	}
	if e.unlock == nil && !e.m.DownloadOnly {
		unlock, err := e.p.lockProject()
		if err != nil {
			return err
		}
		e.unlock = unlock
	}
	e.m.KeepPatches = e.noPlugins
	if !e.m.DownloadOnly && !e.noPlugins {
		locked, err := e.p.locker.LockedRepository(devMode)
		if err != nil {
			return err
		}
		installed, err := locked.Packages()
		if err != nil {
			return err
		}
		if err := e.p.preparePatches(e.m, installed, false); err != nil {
			return err
		}
	}
	return e.m.Execute(local, operations, devMode)
}

// Uninstall removes one installed package under the project lock.
func (e *lockedExecutor) Uninstall(pkg packages.Interface, devMode bool) error {
	if e.unlock == nil {
		unlock, err := e.p.lockProject()
		if err != nil {
			return err
		}
		e.unlock = unlock
	}
	return e.m.Uninstall(e.p.Local, pkg, devMode)
}

func (e *lockedExecutor) release() {
	if e.unlock != nil {
		_ = e.unlock()
	}
}

func (p *Project) installerConfig(o InstallOptions) (resolve.InstallerConfig, error) {
	config := o.config(p)
	var values [3]any
	for i, key := range []string{"lock", "platform", "allow-missing-requirements"} {
		value, err := config.Get(key, 0)
		if err != nil {
			return resolve.InstallerConfig{}, err
		}
		values[i] = value
	}
	overrides, _ := values[1].(*phpjson.Array)
	env := composerconfig.Env(p.Getenv)
	if env == nil {
		env = func(string) (string, bool) { return "", false }
	}
	forCommand := policy.ForCommand
	if o.Plugin != nil {
		forCommand = policy.ForInstaller
	}
	policyConfig, err := forCommand(config, env, o.NoBlocking, o.NoCooldown)
	if err != nil {
		return resolve.InstallerConfig{}, err
	}
	return resolve.InstallerConfig{Lock: phpjson.Truthy(values[0]), Platform: overrides, AllowMissingRequirements: phpjson.Truthy(values[2]), Policy: policyConfig}, nil
}

// noBlocking reports --no-blocking or a variable that turns blocking off, as createPolicyConfig reads them.
// installerConfig has already reported a variable it cannot read.
func (p *Project) noBlocking(o InstallOptions) bool {
	env := composerconfig.Env(p.Getenv)
	if o.NoBlocking || env == nil {
		return o.NoBlocking
	}
	block, _ := policy.BlockingOffInEnv(env)
	return block
}

// lockIntegrity is pico.lock's integrity value for each package that has one.
func (p *Project) lockIntegrity() map[string]install.Integrity {
	integrity := map[string]install.Integrity{}
	for _, locked := range p.Lock.Lock.Packages {
		if locked.Integrity != "" {
			integrity[strings.ToLower(locked.Name)] = install.Integrity{Version: locked.Version, Reference: locked.Dist.Reference, Value: locked.Integrity}
		}
	}
	return integrity
}

// platformFacts is the probe StartPlatformProbe started, or a new one.
func (p *Project) platformFacts() (*platform.Facts, error) {
	if p.PlatformFacts != nil {
		return p.PlatformFacts()
	}
	return probePlatform(p.Ctx, p.Environ, p.Getenv)
}

// StartPlatformProbe probes the PHP on the PATH in the background, so the PHP process runs while the
// project loads, and returns a function that waits for its facts.
func StartPlatformProbe(ctx context.Context, environ []string, getenv func(string) (string, bool)) func() (*platform.Facts, error) {
	done := make(chan struct{})
	var facts *platform.Facts
	var err error
	go func() {
		defer close(done)
		facts, err = probePlatform(ctx, environ, getenv)
	}()
	return func() (*platform.Facts, error) {
		<-done
		return facts, err
	}
}

// probePlatform probes the PHP on the PATH, through the cache next to the store. Without PHP, only
// config.platform describes the platform.
func probePlatform(ctx context.Context, environ []string, getenv func(string) (string, bool)) (*platform.Facts, error) {
	php := platform.FindPHP(getenv)
	if php == "" {
		// No PHP is not an error: the platform is then what config.platform says.
		return nil, nil
	}
	storeDir, err := store.DefaultDir(getenv)
	if err != nil {
		return platform.Probe(ctx, php, environ)
	}
	return platform.CachedProbe(ctx, php, filepath.Join(storeDir, store.FormatVersion, "platform"), environ)
}

func (p *Project) dumpAutoload(m *install.Manager, locker *lock.Locker, o InstallOptions, parsed *classmap.Parsed, cache *classmap.Cache) (bool, error) {
	lockHash, err := lockedContentHash(locker)
	if err != nil {
		return false, err
	}
	devMode := o.DevMode
	opts := p.autoloadOptions(o, &devMode, lockHash)
	if p.scripts != nil && o.runScripts() {
		opts.Scripts = (&scriptEvents{d: p.scripts, local: p.Local}).autoloadScripts
	}
	opts.Cache, p.autoloadMemo = cache, cache
	opts.Cache.Begin()
	opts.Cache.Adopt(parsed)
	for dir, entry := range m.Written {
		for _, f := range entry.Files {
			if f.Link == "" {
				opts.Cache.Know(dir+"/"+f.Path, f.SHA256)
			}
		}
	}
	classMap, err := autoload.Dump(p.IO, p.Local, p.Root, m, opts)
	if err != nil {
		return false, err
	}
	return len(classMap.PsrViolations()) > 0, nil
}

// openAutoloadCache opens the autoload cache while the install runs. Without a previous dump, it also
// parses the root package's folders, which the dump would otherwise parse after the install.
func (p *Project) openAutoloadCache(s *store.Store, parsed *classmap.Parsed) func() *classmap.Cache {
	opened := make(chan *classmap.Cache, 1)
	go func() {
		cache := p.autoloadCache(s)
		if !cache.HasResult() {
			parsed.InspectFolders(p.rootAutoloadDirs(), filepath.Clean(p.VendorDir))
		}
		opened <- cache
	}()
	return sync.OnceValue(func() *classmap.Cache { return <-opened })
}

// rootAutoloadDirs lists the paths the root package's autoload and autoload-dev rules scan.
func (p *Project) rootAutoloadDirs() []string {
	var dirs []string
	add := func(value any) {
		if path, ok := value.(string); ok {
			// Absolute like VendorDir, so the walk can tell the vendor folder.
			if dir, err := filepath.Abs(filepath.Join(p.Dir, path)); err == nil {
				dirs = append(dirs, dir)
			}
		}
	}
	for _, rules := range []any{p.Root.Data().Autoload, p.Root.Data().DevAutoload} {
		for _, kind := range []string{"psr-4", "psr-0", "classmap"} {
			paths, _ := phpjson.Path(rules, kind).(*phpjson.Array)
			if paths == nil {
				continue
			}
			for _, value := range paths.Values() {
				if list, ok := value.(*phpjson.Array); ok {
					for _, path := range list.Values() {
						add(path)
					}
					continue
				}
				add(value)
			}
		}
	}
	return dirs
}

// autoloadCache opens the project's autoload cache, kept in the store so it outlives a deleted vendor
// folder. Each vendor folder gets its own, and all share the classes found in the store's files.
func (p *Project) autoloadCache(s *store.Store) *classmap.Cache {
	cache := classmap.OpenCache(filepath.Join(p.autoloadDir(s.Root()), "cache"))
	cache.Share(filepath.Join(s.Root(), "classes.cache"))
	return cache
}

// autoloadDir holds the store's state for this vendor folder.
func (p *Project) autoloadDir(storeRoot string) string {
	sum := sha256.Sum256([]byte(p.VendorDir))
	return filepath.Join(storeRoot, "autoload", hex.EncodeToString(sum[:16]))
}

// lockedContentHash is the lock's content-hash, which can name the autoloader classes, or "" without a lock.
func lockedContentHash(locker *lock.Locker) (string, error) {
	if locked, err := locker.IsLocked(); err != nil || !locked {
		return "", err
	}
	data, err := locker.LockData()
	if err != nil {
		return "", err
	}
	return phpjson.ToString(phpjson.Path(data, "content-hash")), nil
}

// autoloadOptions are the generator's options from the command's switches and the config. A nil
// devMode follows installed.json.
func (p *Project) autoloadOptions(o InstallOptions, devMode *bool, lockHash string) autoload.Options {
	get := func(key string) any {
		value, _ := o.config(p).Get(key, 0)
		return value
	}
	opts := autoload.Options{
		VendorDir: p.VendorDir, Cwd: p.Dir, DevMode: devMode, LockHash: lockHash,
		Optimize: o.Optimize || o.Authoritative, ClassMapAuthoritative: o.Authoritative,
		Apcu: o.Apcu, ApcuPrefix: o.ApcuPrefix,
		UseIncludePath: phpjson.Truthy(get("use-include-path")), PrependAutoloader: phpjson.Truthy(get("prepend-autoloader")),
		PlatformCheck: get("platform-check"), PlatformFilter: o.PlatformFilter,
	}
	if suffix, ok := get("autoloader-suffix").(string); ok {
		opts.ConfigSuffix = &suffix
	}
	return opts
}

// ensureBinaries is ensureBinariesPresence for every installed package, which recreates missing bin
// proxies. Metapackages have no files, so they have none.
func (p *Project) ensureBinaries(m *install.Manager) error {
	installed, err := p.Local.Packages()
	if err != nil {
		return err
	}
	for _, pkg := range installed {
		path, err := m.InstallPath(pkg)
		if err != nil || path == "" {
			continue
		}
		if err := m.Binaries.Install(pkg, path, false); err != nil {
			return err
		}
	}
	return nil
}

// publishInstall writes pico.lock when this run imported composer.lock or learned integrity values, and
// composer.lock when it rebuilt one. It then leases the store entries the project now uses. A frozen
// install leaves the lock files as they are. With the lock setting off there is no lock to write or index.
func (p *Project) publishInstall(installers *Installers, writeLock bool) error {
	if !p.lockEnabled() || !writeLock {
		return p.lease(installers)
	}
	entries, err := p.storedEntries(installers.Manager)
	if err != nil {
		return err
	}
	filled := !p.Frozen && p.fillIntegrity(entries)
	switch {
	case p.rebuiltComposerLock != nil:
		if err := lock.Save(p.Paths, &p.Lock.Lock, p.rebuiltComposerLock); err != nil {
			return err
		}
		p.rebuiltComposerLock, p.Lock.ComposerLockMissing = nil, false
	case p.Lock.Imported || filled:
		if err := lock.SavePicoLock(p.Paths, p.Lock.Lock, p.Lock.WritesComposerLock); err != nil {
			return err
		}
	}
	p.Lock.Imported = false
	if err := p.writeIndex(entries); err != nil {
		return err
	}
	return p.lease(installers)
}

// lease records the store entries the project now uses, including those of packages this run left
// alone, so pruning the store keeps them.
func (p *Project) lease(installers *Installers) error {
	installed, err := p.Local.Packages()
	if err != nil {
		return err
	}
	ids, err := installers.Manager.StoredIDs(installed)
	if err != nil {
		return err
	}
	slices.Sort(ids)
	return installers.Store.Lease(p.Dir, ids, installers.Manager.StoreMode())
}

// storedEntries are the store entries this run fetched, plus those the store holds for installed packages
// that pico.lock has no integrity for yet, as after an install that found vendor complete.
func (p *Project) storedEntries(m *install.Manager) (map[string]*store.Entry, error) {
	missing := map[string]lock.Locked{}
	for _, locked := range p.Lock.Lock.Packages {
		if locked.Integrity == "" && m.Entries[strings.ToLower(locked.Name)] == nil {
			missing[strings.ToLower(locked.Name)] = locked
		}
	}
	if len(missing) == 0 {
		return m.Entries, nil
	}
	entries := maps.Clone(m.Entries)
	if entries == nil {
		entries = map[string]*store.Entry{}
	}
	installed, err := p.Local.Packages()
	if err != nil {
		return nil, err
	}
	for _, pkg := range installed {
		// Only the locked download has the integrity pico.lock records. Composer keeps a package whose dist
		// changed without a new version, so the installed one can be another download.
		locked, ok := missing[pkg.Name()]
		data := pkg.Data()
		if !ok || locked.Version != pkg.PrettyVersion() || locked.Dist.URL != phpjson.Deref(data.DistURL) ||
			locked.Dist.Reference != phpjson.Deref(data.DistReference) || entries[pkg.Name()] != nil {
			continue
		}
		entry, err := m.StoredEntry(pkg)
		if err != nil {
			return nil, err
		}
		if entry != nil {
			entries[pkg.Name()] = entry
		}
	}
	return entries, nil
}

// fillIntegrity sets the integrity of each locked package that has none from the store entry this run
// installed it from, and reports whether it set any.
func (p *Project) fillIntegrity(entries map[string]*store.Entry) bool {
	filled := false
	for i, locked := range p.Lock.Lock.Packages {
		entry, ok := entries[strings.ToLower(locked.Name)]
		if !ok || locked.Integrity != "" {
			continue
		}
		p.Lock.Lock.Packages[i].Integrity = store.IntegrityOf(entry.ID())
		filled = true
	}
	return filled
}

// writeIndex records which store entry holds each locked package. Packages this run did not fetch keep
// what the previous index knew about the same download.
func (p *Project) writeIndex(fetched map[string]*store.Entry) error {
	lockData, err := os.ReadFile(p.Paths.PicoLock)
	if err != nil {
		return err
	}
	index, err := lock.BuildIndex(lockData, nil)
	if err != nil {
		return err
	}
	path := filepath.Join(p.VendorDir, install.PicoDir, "index.json")
	known := map[string]string{}
	if data, err := os.ReadFile(path); err == nil { // #nosec G304 -- Pico's own index.
		var previous lock.Index
		if json.Unmarshal(data, &previous) == nil {
			for _, entry := range previous.Packages {
				known[entry.Key] = entry.Content
			}
		}
	}
	for i, entry := range index.Packages {
		if stored, ok := fetched[strings.ToLower(entry.Name)]; ok && !strings.HasPrefix(entry.Key, "path:") {
			index.Packages[i].Content = store.IntegrityOf(stored.ID())
		} else if index.Packages[i].Content == "" {
			index.Packages[i].Content = known[entry.Key]
		}
	}
	data, err := json.MarshalIndent(index, "", "    ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil { // #nosec G301 -- PHP's mkdir default; the umask applies.
		return err
	}
	return fsutil.SafeFilePutContents(path, append(data, '\n'), 0o666)
}

// pluginEnabled is isPluginAllowed without the prompt: a plugin no rule disables would run or be asked about.
func pluginEnabled(allow any, name string) bool {
	switch rules := allow.(type) {
	case bool:
		return rules
	case *phpjson.Array:
		for _, key := range rules.Keys() {
			if packages.NameToRegexp(key.String()).MatchString(name) {
				value, _ := rules.Get(key)
				return value == true
			}
		}
	}
	return name != "composer/package-versions-deprecated"
}
