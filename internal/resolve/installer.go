package resolve

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/filterlist"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpsort"
	"github.com/WendellAdriel/pico/internal/platform"
	policyconfig "github.com/WendellAdriel/pico/internal/policy"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// Installer exit codes, as Installer::ERROR_*.
const (
	ErrorNone                       = 0
	ErrorGenericFailure             = 1
	ErrorDependencyResolutionFailed = 2
	ErrorNoLockFileForPartialUpdate = 3
	ErrorLockFileInvalid            = 4
	ErrorAuditFailed                = 5
	ErrorPsrAutoloadViolation       = 6
)

// ConflictedContentHash is the content-hash a lock file gets when a VCS merge conflict is detected.
const ConflictedContentHash = "VCS merge conflict detected. Please run `composer update --lock`."

// LocalRepository is the installed repository the operations change.
type LocalRepository interface {
	repository.Repository
	AddPackage(pkg packages.Interface) error
	RemovePackage(pkg packages.Interface) error
	// IsFresh reports whether nothing was installed before this run.
	IsFresh() bool
}

// Executor runs the local operations, as InstallationManager::execute.
type Executor interface {
	Execute(local LocalRepository, operations []Operation, devMode bool) error
}

// Events dispatches the root package's script events at the installer's lifecycle points.
type Events interface {
	// Script is dispatchScript, for pre-install-cmd and the other command events.
	Script(name string, devMode bool) error
	// Installer is dispatchInstallerEvent with the transaction from present to result.
	Installer(name string, devMode, executeOperations bool, present, result []packages.Interface) error
	// Package is dispatchPackageEvent for one of the run's operations, with the local repository as it is.
	Package(name string, devMode bool, local LocalRepository, operations []Operation, operation Operation) error
}

// InstallerConfig is the part of Composer's config the installer reads.
type InstallerConfig struct {
	// Lock is config.lock: whether a lock file is used at all.
	Lock bool
	// Platform is config.platform, the overrides of the platform packages.
	Platform                 *phpjson.Array
	AllowMissingRequirements bool
	// Policy is the dependency policy config, which decides the advisory, filter list and cooldown filters.
	Policy policyconfig.Config
}

// Installer ports the resolution half of Composer's Installer: update solves the root requirements
// and writes the lock, install verifies the lock and turns it into local operations. Downloads,
// scripts, autoloading and audits are the Executor's and the caller's.
type Installer struct {
	IO IO
	// Verbosity is the IO's verbosity; it controls problem detail and operation output.
	Verbosity ui.Verbosity
	// Verbose is Composer's setVerbose flag, which a dry run turns on; it does not change output.
	Verbose bool
	Config  InstallerConfig
	Root    packages.Interface
	// Repositories are the configured repositories in priority order.
	Repositories []repository.Repository
	Locker       *lock.Locker
	Local        LocalRepository
	Executor     Executor
	// PlatformFacts is what the PHP runtime reports, for the platform repository.
	PlatformFacts *platform.Facts
	Environment   Environment
	// PrePoolCreate is the plugin hook run before each pool is created.
	PrePoolCreate func(event *PrePoolCreateEvent) error
	// DumpAutoload writes the autoloader after the operations ran and reports whether PSR-0 or PSR-4
	// mappings were violated. Nil skips it.
	DumpAutoload func() (psrViolations bool, err error)
	// NotifyInstalls sends notify-on-install's notifications after operations ran, while the rest of the
	// run goes on; Run returns once they are sent. Nil skips it.
	NotifyInstalls func()
	// EnsureBinaries recreates missing bin proxies of every installed package. Nil skips it.
	EnsureBinaries func() error
	// CheckSolution can reject an update's solution before the lock is written. Nil accepts every one.
	CheckSolution func(transaction *LockTransaction) error
	// Operations is how many operations the install from the lock found, which Run sets.
	Operations int
	// Finish writes what the run keeps besides vendor/ before post-install-cmd or post-update-cmd, so
	// their scripts see it and a failing script leaves it. Nil writes nothing.
	Finish func() error
	// Audit audits the packages the run leaves, as target names them ("installed" or "locked"), and
	// returns the auditor's status. Nil skips the audit.
	Audit func(pkgs []packages.Interface, target string) (int, error)
	// Switches, when set, reports which outputs plugins left on while the run went.
	Switches func() (Switches, error)
	// ErrorOnAudit makes a failed audit exit with ErrorAuditFailed.
	ErrorOnAudit bool
	// Events dispatches script events; nil dispatches none. RunScripts is the installer's own switch,
	// which a dry run turns off for every event except pre-operations-exec, as Composer does.
	Events     Events
	RunScripts bool

	DevMode                           bool
	Update                            bool
	Install                           bool
	DryRun                            bool
	DownloadOnly                      bool
	StrictPsrAutoloader               bool
	WriteLock                         bool
	ExecuteOperations                 bool
	DumpAutoloader                    bool
	OptimizeAutoloader                bool
	UpdateMirrors                     bool
	UpdateAllowList                   []string
	UpdateAllowTransitiveDependencies int
	PreferStable                      bool
	PreferLowest                      bool
	MinimalUpdate                     bool
	PlatformFilter                    platform.Filter
	IgnoredTypes                      []string
	AllowedTypes                      []string
	TemporaryConstraints              []Requirement
	AdditionalFixedRepository         repository.Repository
	// PolicyDownloader fetches filter lists from URL sources; PolicyContext bounds those requests.
	PolicyDownloader filterlist.Downloader
	PolicyContext    context.Context

	fixedRootPackage packages.Interface
	lockTransaction  *LockTransaction
	suggestions      []suggestion
}

type suggestion struct{ source, target string }

// NewInstaller sets Composer's defaults: install after update, execute operations, write the lock
// when config.lock allows it, and skip PHP extension packages.
func NewInstaller(io IO, config InstallerConfig, root packages.Interface, repositories []repository.Repository, locker *lock.Locker, local LocalRepository, executor Executor) *Installer {
	return &Installer{
		IO: io, Verbosity: ui.Normal, Config: config, Root: root, Repositories: repositories, Locker: locker,
		Local: local, Executor: executor,
		Install: true, ExecuteOperations: true, WriteLock: config.Lock, DumpAutoloader: true,
		IgnoredTypes: []string{"php-ext", "php-ext-zend"},
	}
}

// SetUpdateAllowList lowercases and deduplicates the packages listed for a partial update.
func (i *Installer) SetUpdateAllowList(names []string) {
	i.UpdateAllowList = nil
	for _, name := range names {
		if name = strings.ToLower(name); !slices.Contains(i.UpdateAllowList, name) {
			i.UpdateAllowList = append(i.UpdateAllowList, name)
		}
	}
}

// LockTransaction is the last update's solution, or nil.
func (i *Installer) LockTransaction() *LockTransaction { return i.lockTransaction }

func (i *Installer) write(v ui.Verbosity, message string) { writeError(i.IO, v, message) }

func (i *Installer) notify(v ui.Verbosity, n ui.Notice) {
	if i.IO != nil {
		ui.Report(i.IO, v, n)
	}
}

func (i *Installer) emit(e ui.Event) { emit(i.IO, e) }

// showProblems reports a failed resolution: message as an error, then advice, which comes before the
// solver's own hints, and the problem text, which it returns.
func (i *Installer) showProblems(problems *SolverProblemsError, ctx ProblemContext, isDevExtraction bool, message string, advice ...string) string {
	pretty, explained, tries := problems.Report(ctx, isDevExtraction)
	if isDevExtraction {
		tries = append([]string{"<pico-muted>Without require-dev this fails, so move what require needs out of require-dev.</pico-muted>"}, tries...)
	}
	i.emit(ui.Event{
		Kind:      ui.EventSolverProblems,
		Verbosity: ui.Quiet,
		Text:      "<error>" + message + "</error>",
		Detail:    strings.Join(append(slices.Clone(advice), pretty), "\n"),
		Problems:  explained,
		Hints:     tries,
	})
	return pretty
}

func (i *Installer) emitCounts(kind ui.EventKind, label string, installs, updates, removals int) {
	text := "<info>" + label + ": " + countLabel(installs, "install") + ", " + countLabel(updates, "update") + ", " + countLabel(removals, "removal") + "</info>"
	i.emit(ui.Event{Kind: kind, Text: text, Installs: installs, Updates: updates, Removals: removals})
}

func (i *Installer) isVerbose() bool     { return i.Verbosity >= ui.Verbose }
func (i *Installer) isVeryVerbose() bool { return i.Verbosity >= ui.VeryVerbose }
func (i *Installer) isDebug() bool       { return i.Verbosity >= ui.Debug }

// Run is Installer::run without plugins, scripts and the audit. It returns the exit code.
func (i *Installer) Run() (int, error) {
	if i.UpdateAllowList != nil && i.UpdateMirrors {
		return 0, errors.New("The installer options updateMirrors and updateAllowList are mutually exclusive.")
	}
	isFreshInstall := i.Local.IsFresh()
	var err error
	locked := false
	if !i.Update {
		if locked, err = i.Locker.IsLocked(); err != nil {
			return 0, err
		}
	}
	if !i.Update && !locked {
		fallback := "Updating dependencies to latest instead of installing from lock file. See https://getcomposer.org/install for more information."
		if !i.WriteLock {
			i.notify(ui.Normal, ui.Note("<warning>Lockfile creation is disabled in config. "+fallback+"</warning>",
				"Lock files are off", "The lock setting is false, so Pico resolves the newest versions that fit "+ui.Escape(ui.ManifestName())+"."))
		} else {
			i.notify(ui.Normal, ui.Note("<warning>No composer.lock file present. "+fallback+"</warning>",
				"No "+ui.Escape(ui.LockName())+" yet", "Pico resolves the newest versions that fit "+ui.Escape(ui.ManifestName())+" and writes the lock file."))
		}
		i.Update = true
	}
	if i.DryRun {
		i.Verbose = true
		i.ExecuteOperations, i.WriteLock, i.DumpAutoloader = false, false, false
		if err := i.mockLocalRepository(); err != nil {
			return 0, err
		}
	}
	if i.DownloadOnly || i.Update && !i.Install {
		i.DumpAutoloader = false
	}
	if i.DryRun {
		i.RunScripts = false
	}
	if err := i.script(i.commandEvent("pre")); err != nil {
		return 0, err
	}

	var code int
	if i.Update {
		code, err = i.doUpdate()
	} else {
		code, err = i.doInstall(false)
	}
	if i.ExecuteOperations && i.Install && i.NotifyInstalls != nil && (err != nil || code == 0) {
		// Nothing reads the notifications' outcome, so they go out while the autoloader is dumped.
		sent := make(chan struct{})
		go func() {
			defer close(sent)
			i.NotifyInstalls()
		}()
		defer func() { <-sent }()
	}
	if err != nil || code != 0 {
		return code, err
	}

	if i.Update {
		suggest := true
		if i.Switches != nil {
			switches, err := i.Switches()
			if err != nil {
				return 0, err
			}
			suggest = switches.Suggest
		}
		if suggest {
			if err := i.outputSuggestions(isFreshInstall); err != nil {
				return 0, err
			}
		}
	}
	if err := i.warnAbandoned(); err != nil {
		return 0, err
	}
	if i.DumpAutoloader {
		text := "<info>Generating autoload files</info>"
		if i.OptimizeAutoloader {
			text = "<info>Generating optimized autoload files</info>"
		}
		i.emit(ui.Event{Kind: ui.EventAutoload, Text: text, Optimized: i.OptimizeAutoloader})
		if i.DumpAutoload != nil {
			violations, err := i.DumpAutoload()
			if err != nil {
				return 0, err
			}
			if i.StrictPsrAutoloader && violations {
				return ErrorPsrAutoloadViolation, nil
			}
		}
	}
	if i.Install && i.ExecuteOperations && i.EnsureBinaries != nil {
		if err := i.EnsureBinaries(); err != nil {
			return 0, err
		}
	}
	if err := i.outputFunding(); err != nil {
		return 0, err
	}
	if i.Install && i.ExecuteOperations && !i.DryRun && !i.DownloadOnly && i.Finish != nil {
		if err := i.Finish(); err != nil {
			return 0, err
		}
	}
	if err := i.script(i.commandEvent("post")); err != nil {
		return 0, err
	}
	return i.audit()
}

// audit is the end of Installer::run: an update that installs nothing audits the lock, aliases
// included, as a branch alias can match advisories the dev branch cannot. Others audit vendor/.
func (i *Installer) audit() (int, error) {
	if i.Audit == nil {
		return 0, nil
	}
	if i.Switches != nil {
		if switches, err := i.Switches(); err != nil || !switches.Audit {
			return 0, err
		}
	}
	target := "installed"
	var pkgs []packages.Interface
	var err error
	if i.Update && !i.Install {
		target = "locked"
		var repo *repository.Lock
		if repo, err = i.Locker.LockedRepository(true); err == nil {
			pkgs, err = repo.Packages()
		}
	} else {
		pkgs, err = i.Local.Packages()
	}
	if err != nil {
		return 0, err
	}
	if len(pkgs) == 0 {
		i.emit(ui.Event{Kind: ui.EventAuditSkipped, Text: "No " + target + " packages - skipping audit."})
		return 0, nil
	}
	status, err := i.Audit(pkgs, target)
	if transportErr, ok := errors.AsType[*transport.TransportError](err); ok {
		i.notify(ui.Normal, failedAuditNotice(target, i.isVerbose(), transportErr))
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if status > 0 && i.ErrorOnAudit {
		return ErrorAuditFailed, nil
	}
	return 0, nil
}

// failedAuditNotice reports an audit that could not reach a repository; the run still succeeds.
func failedAuditNotice(target string, verbose bool, err *transport.TransportError) ui.Notice {
	composer := "<error>Failed to audit " + target + " packages.</error>"
	if verbose {
		composer += "\n<error>[Composer\\Downloader\\TransportException] " + ui.Escape(err.Error()) + "</error>"
	}
	return ui.Failure(composer, "Couldn't audit the "+target+" packages", ui.Escape(err.Error()))
}

// commandEvent is pre-install-cmd, post-update-cmd and the like for this run.
func (i *Installer) commandEvent(when string) string {
	if i.Update {
		return when + "-update-cmd"
	}
	return when + "-install-cmd"
}

func (i *Installer) script(name string) error {
	if !i.RunScripts || i.Events == nil {
		return nil
	}
	return i.Events.Script(name, i.DevMode)
}

// Switches are the outputs of a run that plugins can turn off: symfony/flex silences the package
// suggestions, and php-http/discovery the audit.
type Switches struct {
	Audit   bool `json:"audit"`
	Suggest bool `json:"suggest"`
}

func (i *Installer) outputSuggestions(isFreshInstall bool) error {
	lockedRepo, err := i.Locker.LockedRepository(i.DevMode)
	if err != nil {
		return err
	}
	platformRepo, err := i.createPlatformRepo(false)
	if err != nil {
		return err
	}
	rootRepo, err := repository.NewRootPackage(packages.Clone(i.Root))
	if err != nil {
		return err
	}
	if isFreshInstall {
		i.addSuggestions(i.Root)
	}
	if len(i.suggestions) == 0 {
		return nil
	}
	installedNames := map[string][]string{}
	for _, repo := range []repository.Repository{lockedRepo, platformRepo, rootRepo} {
		pkgs, err := repo.Packages()
		if err != nil {
			return err
		}
		for _, pkg := range pkgs {
			for _, name := range pkg.Names(true) {
				installedNames[name] = append(installedNames[name], pkg.Name())
			}
		}
	}
	count := 0
	for _, s := range i.suggestions {
		providedByOthers := slices.ContainsFunc(installedNames[s.target], func(provider string) bool { return provider != strings.ToLower(s.source) })
		if !providedByOthers {
			count++
		}
	}
	if count > 0 {
		i.write(ui.Normal, "<info>"+strconv.Itoa(count)+" package suggestions were added by new dependencies, use `composer suggest` to see details.</info>")
	}
	return nil
}

func (i *Installer) addSuggestions(pkg packages.Interface) {
	suggests := pkg.Data().Suggests
	if suggests == nil {
		return
	}
	for _, key := range suggests.Keys() {
		i.suggestions = append(i.suggestions, suggestion{pkg.PrettyName(), key.String()})
	}
}

func (i *Installer) warnAbandoned() error {
	lockedRepo, err := i.Locker.LockedRepository(true)
	if err != nil {
		return err
	}
	pkgs, err := lockedRepo.Packages()
	if err != nil {
		return err
	}
	for _, pkg := range pkgs {
		data, isPackage := pkg.(*packages.Package)
		if !isPackage || data.Kind == packages.KindPackage || !data.IsAbandoned() {
			continue
		}
		replacement := "No replacement was suggested"
		name, replaced := data.ReplacementPackage()
		if replaced {
			replacement = "Use " + ui.Escape(name) + " instead"
		}
		notice := ui.Warning(fmt.Sprintf("<warning>Package %s is abandoned, you should avoid using it. %s.</warning>", pkg.PrettyName(), replacement),
			ui.Escape(pkg.PrettyName()+" is abandoned"), "Its author no longer maintains it.")
		if replaced {
			notice = notice.WithTry(ui.Escape("pico require " + name))
		}
		i.notify(ui.Normal, notice)
	}
	return nil
}

func (i *Installer) outputFunding() error {
	if fund := os.Getenv("COMPOSER_FUND"); packages.IsNumeric(fund) && phpjson.ToInt(fund) == 0 {
		return nil
	}
	pkgs, err := i.Local.Packages()
	if err != nil {
		return err
	}
	count := 0
	for _, pkg := range pkgs {
		if data, ok := pkg.(*packages.Package); ok && data.Kind != packages.KindPackage && data.Funding.Len() > 0 {
			count++
		}
	}
	if count == 0 {
		return nil
	}
	plural, verb := "s", "are"
	if count == 1 {
		plural, verb = "", "is"
	}
	i.write(ui.Normal, fmt.Sprintf("<info>%d package%s you are using %s looking for funding.</info>\n<info>Use the `composer fund` command to find out more!</info>", count, plural, verb))
	return nil
}

func (i *Installer) doUpdate() (int, error) {
	platformRepo, err := i.createPlatformRepo(true)
	if err != nil {
		return 0, err
	}
	aliases := i.Root.Data().Aliases
	partial := i.UpdateAllowList != nil || i.UpdateMirrors
	var lockedRepo *repository.Lock
	// A full update ignores a lock file that is not valid JSON, as Composer catches only ParsingException.
	locked, lockErr := i.Locker.IsLocked()
	if _, unparsable := errors.AsType[*jsonfile.ParsingError](lockErr); lockErr != nil && (partial || !unparsable) {
		return 0, lockErr
	}
	if lockErr == nil && locked {
		if lockedRepo, err = i.Locker.LockedRepository(true); err != nil {
			return 0, err
		}
	}
	if partial && lockedRepo == nil {
		what := "only a partial set of packages"
		if i.UpdateMirrors {
			what = "lock file information"
		}
		i.notify(ui.Quiet, ui.Failure("<error>Cannot update "+what+" without a lock file present. Run `composer update` to generate a lock file.</error>",
			"There's no "+ui.Escape(ui.LockName())+" to update", "Updating some packages, or the lock's metadata, needs a lock file first.").WithTry("pico update"))
		return ErrorNoLockFileForPartialUpdate, nil
	}

	i.emit(ui.Event{Kind: ui.EventLoadingRepositories, Text: "<info>Loading composer repositories with package information</info>"})
	set, err := i.createRepositorySet(true, platformRepo, aliases, nil)
	if err != nil {
		return 0, err
	}
	for _, repo := range i.Repositories {
		if err := set.AddRepository(repo); err != nil {
			return 0, err
		}
	}
	if lockedRepo != nil {
		if err := set.AddRepository(lockedRepo); err != nil {
			return 0, err
		}
	}
	request, err := i.createRequest(platformRepo, lockedRepo)
	if err != nil {
		return 0, err
	}
	if err := i.requirePackagesForUpdate(request, lockedRepo, true); err != nil {
		return 0, err
	}
	if i.UpdateAllowList != nil {
		request.SetUpdateAllowList(i.UpdateAllowList, i.UpdateAllowTransitiveDependencies)
	}
	policy, err := i.createPolicy(true, request)
	if err != nil {
		return 0, err
	}
	pool, err := set.CreatePool(request, PoolOptions{
		IO: i.IO, PrePoolCreate: i.PrePoolCreate, Optimizer: i.createPoolOptimizer(policy),
		IgnoredTypes: i.IgnoredTypes, AllowedTypes: i.AllowedTypes,
		AdvisoryFilter: i.createAdvisoryPoolFilter(), FilterListFilter: i.createFilterListPoolFilter(policyconfig.ScopeUpdate),
		CooldownFilter: i.createCooldownPoolFilter(), VeryVerbose: i.isVeryVerbose(),
	})
	if err != nil {
		return 0, err
	}

	i.emit(ui.Event{Kind: ui.EventResolving, Text: "<info>Updating dependencies</info>"})
	solver := NewSolver(policy, pool, i.IO)
	transaction, err := solver.Solve(request, i.PlatformFilter)
	if problems, ok := errors.AsType[*SolverProblemsError](err); ok {
		message := "Your requirements could not be resolved to an installable set of packages."
		pretty := i.showProblems(problems, i.problemContext(set, request, pool), false, message)
		if !i.DevMode {
			i.notify(ui.Quiet, ui.Note("<warning>Running update with --no-dev does not mean require-dev is ignored, it just means the packages will not be installed. If dev requirements are blocking the update you have to resolve those problems.</warning>",
				"--no-dev still resolves require-dev", "It only skips installing those packages, so dev requirements can block the update too."))
		}
		i.githubActionError(message + "\n" + pretty)
		return ErrorDependencyResolutionFailed, nil
	}
	if err != nil {
		return 0, err
	}
	i.lockTransaction = transaction
	i.write(ui.Verbose, "Analyzed "+strconv.Itoa(pool.Count())+" packages to resolve dependencies")
	i.write(ui.Verbose, "Analyzed "+strconv.Itoa(solver.RuleSetSize())+" rules to resolve dependencies")

	if len(transaction.Operations()) == 0 {
		i.emit(ui.Event{Kind: ui.EventLockUnchanged, Text: "Nothing to modify in lock file"})
		if i.MinimalUpdate && i.UpdateAllowList == nil {
			fresh, err := i.Locker.IsFresh()
			if err != nil {
				return 0, err
			}
			if fresh {
				i.notify(ui.Normal, ui.Warning("<warning>The --minimal-changes option should be used with package arguments or after modifying composer.json requirements, otherwise it will likely not yield any dependency changes.</warning>",
					"--minimal-changes has nothing to do", ui.Escape(ui.ManifestName())+" hasn't changed and no packages were named, so the lock stays as it is."))
			}
		}
	}
	if code, err := i.extractDevPackages(transaction, platformRepo, aliases, policy, lockedRepo); err != nil || code != 0 {
		return code, err
	}

	if i.CheckSolution != nil {
		if err := i.CheckSolution(transaction); err != nil {
			return 0, err
		}
	}
	i.outputLockOperations(transaction)
	root := i.Root.Data()
	updated, err := i.Locker.SetLockData(lock.Contents{
		Packages:          transaction.NewLockPackages(false, i.UpdateMirrors),
		DevPackages:       transaction.NewLockPackages(true, i.UpdateMirrors),
		Platform:          platform.Requirements(i.Root.Links(packages.Require)),
		PlatformDev:       platform.Requirements(i.Root.Links(packages.DevRequire)),
		Aliases:           transaction.Aliases(aliases),
		MinimumStability:  root.MinimumStability,
		StabilityFlags:    root.StabilityFlags,
		PreferStable:      i.PreferStable || root.PreferStable,
		PreferLowest:      i.PreferLowest,
		PlatformOverrides: i.Config.Platform,
	}, i.WriteLock && i.ExecuteOperations)
	if err != nil {
		return 0, err
	}
	if updated && i.WriteLock && i.ExecuteOperations {
		i.emit(ui.Event{Kind: ui.EventLockWritten, Text: "<info>Writing lock file</info>"})
	}
	if i.Install {
		return i.doInstall(true)
	}
	return 0, nil
}

func (i *Installer) outputLockOperations(transaction *LockTransaction) {
	var installsUpdates, uninstalls []Operation
	var installNames, updateNames, uninstallNames []string
	for _, operation := range transaction.Operations() {
		switch op := operation.(type) {
		case InstallOperation:
			installsUpdates = append(installsUpdates, op)
			installNames = append(installNames, op.Package.PrettyName()+":"+FullPrettyVersion(op.Package, true, DisplaySourceRefIfDev))
		case UpdateOperation:
			if i.UpdateMirrors && op.Initial.Name() == op.Target.Name() && op.Initial.Version() == op.Target.Version() {
				continue
			}
			installsUpdates = append(installsUpdates, op)
			updateNames = append(updateNames, op.Target.PrettyName()+":"+FullPrettyVersion(op.Target, true, DisplaySourceRefIfDev))
		case UninstallOperation:
			uninstalls = append(uninstalls, op)
			uninstallNames = append(uninstallNames, op.Package.PrettyName())
		}
	}
	if len(transaction.Operations()) > 0 && i.Config.Lock {
		i.emitCounts(ui.EventLockOperations, "Lock file operations", len(installNames), len(updateNames), len(uninstalls))
		i.listNames("Installs", installNames)
		i.listNames("Updates", updateNames)
		i.listNames("Removals", uninstallNames)
	}
	byName := func(a, b Operation) int {
		return strings.Compare(operationPackage(a).Name(), operationPackage(b).Name())
	}
	phpsort.Usort(uninstalls, byName)
	phpsort.Usort(installsUpdates, byName)
	for _, operation := range append(uninstalls, installsUpdates...) {
		if install, ok := operation.(InstallOperation); ok {
			i.addSuggestions(install.Package)
		}
		isAlias := strings.Contains(operation.Type(), "Alias")
		if !i.Config.Lock || (isAlias && !i.isDebug()) {
			continue
		}
		sourceRepo := ""
		if i.isVeryVerbose() && !isAlias {
			if repo := operationPackage(operation).Repository(); repo != nil {
				sourceRepo = " from " + repo.Name()
			}
		}
		row := OperationRow(operation, true)
		row.Note = strings.TrimPrefix(sourceRepo, " ")
		i.emit(ui.Event{Kind: ui.EventLockOperation, Text: "  - " + operation.Show(true) + sourceRepo, Row: row})
	}
}

func countLabel(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return strconv.Itoa(n) + " " + noun
}

func (i *Installer) listNames(label string, names []string) {
	if len(names) > 0 {
		i.write(ui.Verbose, label+": "+strings.Join(names, ", "))
	}
}

func (i *Installer) extractDevPackages(transaction *LockTransaction, platformRepo *repository.Platform, aliases []packages.RootAlias, policy Policy, lockedRepo *repository.Lock) (int, error) {
	if len(i.Root.Links(packages.DevRequire)) == 0 {
		return 0, nil
	}
	resultRepo, err := repository.NewArray()
	if err != nil {
		return 0, err
	}
	for _, pkg := range transaction.NewLockPackages(false, false) {
		reloaded, err := packages.Loader{LoadOptions: true}.Load(packages.Dump(pkg), packages.KindComplete)
		if err != nil {
			return 0, err
		}
		if err := resultRepo.AddPackage(reloaded); err != nil {
			return 0, err
		}
	}
	set, err := i.createRepositorySet(true, platformRepo, aliases, nil)
	if err != nil {
		return 0, err
	}
	if err := set.AddRepository(resultRepo); err != nil {
		return 0, err
	}
	request, err := i.createRequest(platformRepo, nil)
	if err != nil {
		return 0, err
	}
	if err := i.requirePackagesForUpdate(request, lockedRepo, false); err != nil {
		return 0, err
	}
	pool, err := set.CreatePoolWithAllPackages()
	if err != nil {
		return 0, err
	}
	nonDev, err := NewSolver(policy, pool, i.IO).Solve(request, i.PlatformFilter)
	if problems, ok := errors.AsType[*SolverProblemsError](err); ok {
		message := "Unable to find a compatible set of packages based on your non-dev requirements alone."
		pretty := i.showProblems(problems, i.problemContext(set, request, pool), true, message,
			"Your requirements can be resolved successfully when require-dev packages are present.",
			"You may need to move packages from require-dev or some of their dependencies to require.")
		i.githubActionError(message + "\n" + pretty)
		return ErrorDependencyResolutionFailed, nil
	}
	if err != nil {
		return 0, err
	}
	transaction.SetNonDevPackages(nonDev)
	return 0, nil
}

func (i *Installer) doInstall(alreadySolved bool) (int, error) {
	if !alreadySolved {
		data, err := i.Locker.LockData()
		if err != nil {
			return 0, err
		}
		if hash, _ := data.GetString("content-hash"); hash == ConflictedContentHash {
			i.notify(ui.Quiet, ui.Failure("<error>"+ConflictedContentHash+"</error>",
				ui.Escape(ui.LockName())+" has a merge conflict", "Version control marked its content-hash as conflicted.").WithTry("pico update --lock"))
			return ErrorLockFileInvalid, nil
		}
	}
	if i.Config.Lock {
		including := ""
		if i.DevMode {
			including = " (including require-dev)"
		}
		i.emit(ui.Event{Kind: ui.EventInstallingFromLock, Text: "<info>Installing dependencies from lock file" + including + "</info>", Dev: i.DevMode})
	}
	lockedRepo, err := i.Locker.LockedRepository(i.DevMode)
	if err != nil {
		return 0, err
	}
	if !alreadySolved {
		if code, err := i.verifyLock(lockedRepo); err != nil || code != 0 {
			return code, err
		}
	}

	present, err := i.Local.Packages()
	if err != nil {
		return 0, err
	}
	result, err := lockedRepo.Packages()
	if err != nil {
		return 0, err
	}
	local, err := NewTransaction(present, result)
	if err != nil {
		return 0, err
	}
	if i.Events != nil {
		if err := i.Events.Installer("pre-operations-exec", i.DevMode, i.ExecuteOperations, present, result); err != nil {
			return 0, err
		}
	}
	var installs, updates, uninstalls []string
	for _, operation := range local.Operations() {
		switch op := operation.(type) {
		case InstallOperation:
			installs = append(installs, op.Package.PrettyName()+":"+FullPrettyVersion(op.Package, true, DisplaySourceRefIfDev))
		case UpdateOperation:
			updates = append(updates, op.Target.PrettyName()+":"+FullPrettyVersion(op.Target, true, DisplaySourceRefIfDev))
		case UninstallOperation:
			uninstalls = append(uninstalls, op.Package.PrettyName())
		}
	}
	i.Operations = len(local.Operations())
	if len(installs)+len(updates)+len(uninstalls) == 0 {
		i.emit(ui.Event{Kind: ui.EventNothingToInstall, Text: "Nothing to install, update or remove"})
	} else {
		i.emitCounts(ui.EventPackageOperations, "Package operations", len(installs), len(updates), len(uninstalls))
		i.listNames("Installs", installs)
		i.listNames("Updates", updates)
		i.listNames("Removals", uninstalls)
	}
	if i.ExecuteOperations {
		if i.Executor != nil {
			names, err := i.Locker.DevPackageNames()
			if err != nil {
				return 0, err
			}
			if named, ok := i.Local.(interface{ SetDevPackageNames(names []string) }); ok {
				named.SetDevPackageNames(names)
			}
			if err := i.Executor.Execute(i.Local, local.Operations(), i.DevMode); err != nil {
				return 0, err
			}
		}
		return 0, nil
	}
	for _, operation := range local.Operations() {
		if !strings.Contains(operation.Type(), "Alias") || i.isDebug() {
			i.emit(ui.Event{Kind: ui.EventPackageOperation, Text: "  - " + operation.Show(false), Row: OperationRow(operation, false)})
		}
	}
	return 0, nil
}

// verifyLock solves the locked packages against the current platform; any change means the lock
// cannot be installed as it is.
func (i *Installer) verifyLock(lockedRepo *repository.Lock) (int, error) {
	i.emit(ui.Event{Kind: ui.EventPlatformChecked, Text: "<info>Verifying lock file contents can be installed on current platform.</info>"})
	platformRepo, err := i.createPlatformRepo(false)
	if err != nil {
		return 0, err
	}
	policy, err := i.createPolicy(false, nil)
	if err != nil {
		return 0, err
	}
	set, err := i.createRepositorySet(false, platformRepo, nil, lockedRepo)
	if err != nil {
		return 0, err
	}
	if err := set.AddRepository(lockedRepo); err != nil {
		return 0, err
	}
	request, err := i.createRequest(platformRepo, lockedRepo)
	if err != nil {
		return 0, err
	}
	fresh, err := i.Locker.IsFresh()
	if err != nil {
		return 0, err
	}
	if !fresh {
		i.notify(ui.Quiet, ui.Warning("<warning>Warning: The lock file is not up to date with the latest changes in composer.json. You may be getting outdated dependencies. It is recommended that you run `composer update` or `composer update <package name>`.</warning>",
			ui.Escape(ui.LockName())+" is out of date", ui.Escape(ui.ManifestName())+" changed after the lock was written, so this install may use old versions.").
			WithTry("pico update", ui.Escape("pico update <package>")))
	}
	missing, err := i.Locker.MissingRequirementInfo(i.Root, i.DevMode)
	if err != nil {
		return 0, err
	}
	if len(missing) > 0 {
		i.write(ui.Normal, strings.Join(missing, "\n"))
		if !i.Config.AllowMissingRequirements {
			return ErrorLockFileInvalid, nil
		}
	}
	lockedPackages, err := lockedRepo.Packages()
	if err != nil {
		return 0, err
	}
	for _, pkg := range lockedPackages {
		request.FixLockedPackage(pkg)
	}
	rootRequires := i.Root.Links(packages.Require)
	if i.DevMode {
		rootRequires = mergeLinks(rootRequires, i.Root.Links(packages.DevRequire))
	}
	for _, link := range rootRequires {
		if packages.IsPlatformPackage(link.Target) {
			if err := request.RequireName(link.Target, link.Constraint); err != nil {
				return 0, err
			}
		}
	}
	lockPlatform, err := i.Locker.PlatformRequirements(i.DevMode)
	if err != nil {
		return 0, err
	}
	for _, link := range lockPlatform {
		if _, required := rootRequires.Get(link.Target); !required {
			if err := request.RequireName(link.Target, link.Constraint); err != nil {
				return 0, err
			}
		}
	}
	pool, err := set.CreatePool(request, PoolOptions{
		IO: i.IO, PrePoolCreate: i.PrePoolCreate, IgnoredTypes: i.IgnoredTypes, AllowedTypes: i.AllowedTypes,
		FilterListFilter: i.createFilterListPoolFilter(policyconfig.ScopeInstall), VeryVerbose: i.isVeryVerbose(),
	})
	if err != nil {
		return 0, err
	}
	transaction, err := NewSolver(policy, pool, i.IO).Solve(request, i.PlatformFilter)
	if problems, ok := errors.AsType[*SolverProblemsError](err); ok {
		message := "Your lock file does not contain a compatible set of packages. Please run composer update."
		pretty := i.showProblems(problems, i.problemContext(set, request, pool), false, message)
		i.githubActionError(message + "\n" + pretty)
		return ErrorDependencyResolutionFailed, nil
	}
	if err != nil {
		return 0, err
	}
	if len(transaction.Operations()) > 0 {
		i.notify(ui.Quiet, ui.Failure("<error>Your lock file cannot be installed on this system without changes. Please run composer update.</error>",
			ui.Escape(ui.LockName())+" doesn't fit this system", "Installing it would need different versions than the lock lists.").WithTry("pico update"))
		return ErrorLockFileInvalid, nil
	}
	return 0, nil
}

// mergeLinks is array_merge on links keyed by target: a later link replaces an earlier one in place.
func mergeLinks(a, b packages.Links) packages.Links {
	merged := slices.Clone(a)
	for _, link := range b {
		merged = merged.Set(link)
	}
	return merged
}

func (i *Installer) problemContext(set *RepositorySet, request *Request, pool *Pool) ProblemContext {
	return ProblemContext{RepositorySet: set, Request: request, Pool: pool, Verbose: i.isVerbose(), Environment: i.Environment}
}

// githubActionError annotates the run on GitHub Actions, outside Composer's own test suite.
func (i *Installer) githubActionError(message string) {
	if !phpjson.Truthy(os.Getenv("GITHUB_ACTIONS")) || phpjson.Truthy(os.Getenv("COMPOSER_TESTS_ARE_RUNNING")) {
		return
	}
	escaped := strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(message)
	i.write(ui.Normal, "::error ::"+escaped)
}

func (i *Installer) createPlatformRepo(forUpdate bool) (*repository.Platform, error) {
	overrides := i.Config.Platform
	if !forUpdate {
		var err error
		if overrides, err = i.Locker.PlatformOverrides(); err != nil {
			return nil, err
		}
	}
	facts := i.PlatformFacts
	if facts == nil {
		facts = &platform.Facts{Constants: phpjson.NewArray()}
	}
	repo, err := platform.New(facts, overrides)
	if err != nil {
		return nil, err
	}
	return repository.NewPlatform(repo)
}

func (i *Installer) createRepositorySet(forUpdate bool, platformRepo *repository.Platform, rootAliases []packages.RootAlias, lockedRepo *repository.Lock) (*RepositorySet, error) {
	root := i.Root.Data()
	var minimumStability string
	var flags *phpjson.Array
	var requires []Requirement
	if forUpdate {
		minimumStability, flags = root.MinimumStability, orEmptyArray(root.StabilityFlags).Clone()
		for _, link := range mergeLinks(i.Root.Links(packages.Require), i.Root.Links(packages.DevRequire)) {
			requires = append(requires, Requirement{link.Target, link.Constraint})
		}
	} else {
		var err error
		if minimumStability, err = i.Locker.MinimumStability(); err != nil {
			return nil, err
		}
		if flags, err = i.Locker.StabilityFlags(); err != nil {
			return nil, err
		}
		flags = flags.Clone()
		lockedPackages, err := lockedRepo.Packages()
		if err != nil {
			return nil, err
		}
		for _, pkg := range lockedPackages {
			constraint := version.NewSingle(version.OpEQ, pkg.Version())
			constraint.SetPrettyString(pkg.PrettyVersion())
			requires = setRequirement(requires, Requirement{pkg.Name(), constraint})
		}
	}
	var rootRequires []Requirement
	for _, req := range requires {
		if i.PlatformFilter.IsIgnored(req.Name) {
			continue
		}
		if i.PlatformFilter.IsList() {
			req.Constraint = i.PlatformFilter.FilterConstraint(req.Name, req.Constraint, true)
		}
		rootRequires = append(rootRequires, req)
	}

	fixed := packages.Clone(i.Root)
	setRootLinks(fixed, packages.Require, nil)
	setRootLinks(fixed, packages.DevRequire, nil)
	i.fixedRootPackage = fixed
	flags.SetString(i.Root.Name(), int64(packages.Stabilities[version.ParseStability(i.Root.Version())]))

	references := map[string]string{}
	if root.References != nil {
		for _, key := range root.References.Keys() {
			value, _ := root.References.Get(key)
			references[key.String()] = phpjson.ToString(value)
		}
	}
	set := NewRepositorySet(minimumStability, flags, rootAliases, references, rootRequires, i.TemporaryConstraints)
	rootRepo, err := repository.NewRootPackage(fixed)
	if err != nil {
		return nil, err
	}
	if err := set.AddRepository(rootRepo); err != nil {
		return nil, err
	}
	if err := set.AddRepository(platformRepo); err != nil {
		return nil, err
	}
	if i.AdditionalFixedRepository != nil {
		if isInstalledRepository(i.AdditionalFixedRepository) {
			set.AllowInstalledRepositories()
		}
		if err := set.AddRepository(i.AdditionalFixedRepository); err != nil {
			return nil, err
		}
	}
	return set, nil
}

// isInstalledRepository reports an installed repository, looking one level into a composite as Composer does.
func isInstalledRepository(repo repository.Repository) bool {
	repos := []repository.Repository{repo}
	if composite, ok := repo.(*repository.Composite); ok {
		repos = composite.Repositories()
	}
	return slices.ContainsFunc(repos, func(repo repository.Repository) bool {
		switch repo.(type) {
		case *repository.Installed, *repository.InstalledArray, *repository.InstalledFilesystem:
			return true
		}
		return false
	})
}

// setRequirement is $requires[$name] = $constraint: a requirement replaces the one to the same name in place.
func setRequirement(requires []Requirement, req Requirement) []Requirement {
	for i, existing := range requires {
		if existing.Name == req.Name {
			requires[i] = req
			return requires
		}
	}
	return append(requires, req)
}

// setRootLinks is setRequires and setDevRequires: a root alias passes the links on to its root package.
func setRootLinks(pkg packages.Interface, linkType string, links packages.Links) {
	switch p := pkg.(type) {
	case *packages.Package:
		p.SetLinks(linkType, links)
	case *packages.Alias:
		p.SetLinks(linkType, links)
	}
}

func orEmptyArray(a *phpjson.Array) *phpjson.Array {
	if a == nil {
		return phpjson.NewArray()
	}
	return a
}

func (i *Installer) createPolicy(forUpdate bool, request *Request) (*DefaultPolicy, error) {
	var preferStable, preferLowest *bool
	if !forUpdate {
		var err error
		if preferStable, err = i.Locker.PreferStable(); err != nil {
			return nil, err
		}
		if preferLowest, err = i.Locker.PreferLowest(); err != nil {
			return nil, err
		}
	}
	stable := i.PreferStable || i.Root.Data().PreferStable
	if preferStable != nil {
		stable = *preferStable
	}
	lowest := i.PreferLowest
	if preferLowest != nil {
		lowest = *preferLowest
	}
	var preferred map[string]string
	if forUpdate && i.MinimalUpdate && request != nil && request.LockedRepository() != nil {
		preferred = map[string]string{}
		lockedPackages, err := request.LockedRepository().Packages()
		if err != nil {
			return nil, err
		}
		for _, pkg := range lockedPackages {
			if _, isAlias := pkg.(*packages.Alias); isAlias || request.IsInUpdateAllowList(pkg.Name()) {
				continue
			}
			preferred[pkg.Name()] = pkg.Version()
		}
	}
	return NewDefaultPolicy(stable, lowest, preferred), nil
}

// createRequest fixes the root package and the platform packages, except the platform packages the
// root provides in a matching version.
func (i *Installer) createRequest(platformRepo *repository.Platform, lockedRepo *repository.Lock) (*Request, error) {
	request := NewRequest(lockedRepo)
	request.FixPackage(i.fixedRootPackage)
	if alias, ok := i.fixedRootPackage.(*packages.Alias); ok {
		request.FixPackage(alias.AliasOf())
	}
	fixed, err := platformRepo.Packages()
	if err != nil {
		return nil, err
	}
	if i.AdditionalFixedRepository != nil {
		additional, err := i.AdditionalFixedRepository.Packages()
		if err != nil {
			return nil, err
		}
		fixed = concat(fixed, additional)
	}
	provides := i.fixedRootPackage.Links(packages.Provide)
	for _, pkg := range fixed {
		provided, ok := provides.Get(pkg.Name())
		if pkg.Repository() != packages.Repository(platformRepo) || !ok || !provided.Constraint.Matches(version.NewSingle(version.OpEQ, pkg.Version())) {
			request.FixPackage(pkg)
		}
	}
	return request, nil
}

func (i *Installer) requirePackagesForUpdate(request *Request, lockedRepo *repository.Lock, includeDevRequires bool) error {
	if !i.UpdateMirrors {
		links := i.Root.Links(packages.Require)
		if includeDevRequires {
			links = mergeLinks(links, i.Root.Links(packages.DevRequire))
		}
		for _, link := range links {
			if err := request.RequireName(link.Target, link.Constraint); err != nil {
				return err
			}
		}
		return nil
	}
	var excluded []string
	if !includeDevRequires {
		var err error
		if excluded, err = i.Locker.DevPackageNames(); err != nil {
			return err
		}
	}
	lockedPackages, err := lockedRepo.Packages()
	if err != nil {
		return err
	}
	for _, pkg := range lockedPackages {
		if _, isAlias := pkg.(*packages.Alias); isAlias || slices.Contains(excluded, pkg.Name()) {
			continue
		}
		if err := request.RequireName(pkg.Name(), version.NewSingle(version.OpEQ, pkg.Version())); err != nil {
			return err
		}
	}
	return nil
}

func (i *Installer) createAdvisoryPoolFilter() *AdvisoryPoolFilter {
	config := i.Config.Policy
	if !config.Enabled || !config.Advisories.ShouldBlock(policyconfig.ScopeUpdate) || i.UpdateMirrors {
		return nil
	}
	return &AdvisoryPoolFilter{Config: config, IO: i.IO}
}

func (i *Installer) createFilterListPoolFilter(scope string) *FilterListPoolFilter {
	config := i.Config.Policy
	if !config.Enabled {
		return nil
	}
	hasUpdateLists := len(config.ActiveBlockFilterLists(policyconfig.ScopeUpdate)) > 0
	hasInstallLists := len(config.ActiveBlockFilterLists(policyconfig.ScopeInstall)) > 0
	// An update installs the locked packages it keeps, so the install scope lists need the filter too.
	if scope == policyconfig.ScopeInstall && !hasInstallLists || scope == policyconfig.ScopeUpdate && !hasUpdateLists && !hasInstallLists {
		return nil
	}
	return &FilterListPoolFilter{Config: config, BlockScope: scope, Repositories: i.Repositories, Downloader: i.PolicyDownloader, Context: i.PolicyContext, IO: i.IO}
}

func (i *Installer) createCooldownPoolFilter() *CooldownPoolFilter {
	config := i.Config.Policy
	if !config.Enabled || !config.Cooldown.ShouldBlock(policyconfig.ScopeUpdate) || i.UpdateMirrors {
		return nil
	}
	return &CooldownPoolFilter{Config: config.Cooldown}
}

func (i *Installer) createPoolOptimizer(policy Policy) *PoolOptimizer {
	if os.Getenv("COMPOSER_POOL_OPTIMIZER") == "0" {
		write(i.IO, ui.Debug, "Pool Optimizer was disabled for debugging purposes.")
		return nil
	}
	return NewPoolOptimizer(policy)
}

// mockLocalRepository is mockLocalRepositories: a dry run works on a copy of the installed packages.
func (i *Installer) mockLocalRepository() error {
	pkgs, err := i.Local.Packages()
	if err != nil {
		return err
	}
	var keys []string
	copies := map[string]packages.Interface{}
	for _, pkg := range pkgs {
		key := packageString(pkg)
		if _, seen := copies[key]; !seen {
			keys = append(keys, key)
		}
		copies[key] = packages.Clone(pkg)
	}
	mock := repository.NewInstalledArray()
	for _, key := range keys {
		pkg := copies[key]
		if alias, ok := pkg.(*packages.Alias); ok {
			if of, ok := copies[packageString(alias.AliasOf())].(*packages.Package); ok {
				pkg = packages.NewAlias(of, alias.Version(), alias.PrettyVersion())
				pkg.(*packages.Alias).RootPackageAlias = alias.RootPackageAlias
			}
		}
		if err := mock.AddPackage(pkg); err != nil {
			return err
		}
	}
	i.Local = mock
	return nil
}

// packageString is (string) $package: the unique name, and for an alias what it aliases.
func packageString(pkg packages.Interface) string {
	if alias, ok := pkg.(*packages.Alias); ok {
		return alias.String()
	}
	return packages.UniqueName(pkg)
}
