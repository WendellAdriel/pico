package resolve

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpsort"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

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
	text := "<info>" + label + ": " + ui.Count(installs, "install") + ", " + ui.Count(updates, "update") + ", " + ui.Count(removals, "removal") + "</info>"
	i.emit(ui.Event{Kind: kind, Text: text, Installs: installs, Updates: updates, Removals: removals, DownloadOnly: i.DownloadOnly})
}

func (i *Installer) isVerbose() bool     { return i.Verbosity >= ui.Verbose }
func (i *Installer) isVeryVerbose() bool { return i.Verbosity >= ui.VeryVerbose }
func (i *Installer) isDebug() bool       { return i.Verbosity >= ui.Debug }

// failedAuditNotice reports an audit that could not reach a repository; the run still succeeds.
func failedAuditNotice(target string, verbose bool, err *transport.TransportError) ui.Notice {
	composer := "<error>Failed to audit " + target + " packages.</error>"
	if verbose {
		composer += "\n<error>[Composer\\Downloader\\TransportException] " + ui.Escape(err.Error()) + "</error>"
	}
	return ui.Failure(composer, "Couldn't audit the "+target+" packages", ui.Escape(err.Error()))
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
	if fund := os.Getenv("COMPOSER_FUND"); phpjson.IsNumeric(fund) && phpjson.ToInt(fund) == 0 {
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

func (i *Installer) listNames(label string, names []string) {
	if len(names) > 0 {
		i.write(ui.Verbose, label+": "+strings.Join(names, ", "))
	}
}

// githubActionError annotates the run on GitHub Actions, outside Composer's own test suite.
func (i *Installer) githubActionError(message string) {
	if !phpjson.Truthy(os.Getenv("GITHUB_ACTIONS")) || phpjson.Truthy(os.Getenv("COMPOSER_TESTS_ARE_RUNNING")) {
		return
	}
	escaped := strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(message)
	i.write(ui.Normal, "::error ::"+escaped)
}
