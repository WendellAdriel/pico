package resolve

import (
	"fmt"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpsort"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// Operation is one step of a transaction, as Composer's OperationInterface.
type Operation interface {
	// Type is the operation type: install, update, uninstall, markAliasInstalled or markAliasUninstalled.
	Type() string
	// Show describes the operation with console tags; lock says "Locking" for installs.
	Show(lock bool) string
}

// InstallOperation installs a package.
type InstallOperation struct{ Package packages.Interface }

// UpdateOperation replaces Initial with Target.
type UpdateOperation struct{ Initial, Target packages.Interface }

// UninstallOperation removes a package.
type UninstallOperation struct{ Package packages.Interface }

// MarkAliasInstalledOperation records an alias as installed.
type MarkAliasInstalledOperation struct{ Package *packages.Alias }

// MarkAliasUninstalledOperation records an alias as removed.
type MarkAliasUninstalledOperation struct{ Package *packages.Alias }

func (InstallOperation) Type() string              { return "install" }
func (UpdateOperation) Type() string               { return "update" }
func (UninstallOperation) Type() string            { return "uninstall" }
func (MarkAliasInstalledOperation) Type() string   { return "markAliasInstalled" }
func (MarkAliasUninstalledOperation) Type() string { return "markAliasUninstalled" }

// Show implements Operation.
func (o InstallOperation) Show(lock bool) string {
	action := "Installing "
	if lock {
		action = "Locking "
	}
	return action + "<info>" + o.Package.PrettyName() + "</info> (<comment>" + FullPrettyVersion(o.Package, true, DisplaySourceRefIfDev) + "</comment>)"
}

// Show implements Operation.
func (o UninstallOperation) Show(bool) string {
	return "Removing <info>" + o.Package.PrettyName() + "</info> (<comment>" + FullPrettyVersion(o.Package, true, DisplaySourceRefIfDev) + "</comment>)"
}

// Show implements Operation.
func (o UpdateOperation) Show(bool) string {
	from := FullPrettyVersion(o.Initial, true, DisplaySourceRefIfDev)
	to := FullPrettyVersion(o.Target, true, DisplaySourceRefIfDev)
	if from == to && !equalRefs(o.Initial.Data().SourceReference, o.Target.Data().SourceReference) {
		from, to = FullPrettyVersion(o.Initial, true, DisplaySourceRef), FullPrettyVersion(o.Target, true, DisplaySourceRef)
	} else if from == to && !equalRefs(o.Initial.Data().DistReference, o.Target.Data().DistReference) {
		from, to = FullPrettyVersion(o.Initial, true, DisplayDistRef), FullPrettyVersion(o.Target, true, DisplayDistRef)
	}
	action := "Downgrading"
	if upgrade, _ := version.IsUpgrade(o.Initial.Version(), o.Target.Version()); upgrade {
		action = "Upgrading"
	}
	return action + " <info>" + o.Initial.PrettyName() + "</info> (<comment>" + from + "</comment> => <comment>" + to + "</comment>)"
}

// Show implements Operation.
func (o MarkAliasInstalledOperation) Show(bool) string {
	return o.showAlias("installed")
}

// Show implements Operation.
func (o MarkAliasUninstalledOperation) Show(bool) string {
	return MarkAliasInstalledOperation(o).showAlias("uninstalled")
}

func (o MarkAliasInstalledOperation) showAlias(state string) string {
	of := o.Package.AliasOf()
	return "Marking <info>" + o.Package.PrettyName() + "</info> (<comment>" + FullPrettyVersion(o.Package, true, DisplaySourceRefIfDev) +
		"</comment>) as " + state + ", alias of <info>" + of.PrettyName() + "</info> (<comment>" + FullPrettyVersion(of, true, DisplaySourceRefIfDev) + "</comment>)"
}

// OperationRow describes an operation for a View: its action, package and versions.
func OperationRow(op Operation, lock bool) ui.PackageRow {
	switch op := op.(type) {
	case InstallOperation:
		action := ui.ActionInstall
		if lock {
			action = ui.ActionLock
		}
		return ui.PackageRow{Action: action, Name: op.Package.PrettyName(), To: FullPrettyVersion(op.Package, true, DisplaySourceRefIfDev)}
	case UninstallOperation:
		return ui.PackageRow{Action: ui.ActionRemove, Name: op.Package.PrettyName(), To: FullPrettyVersion(op.Package, true, DisplaySourceRefIfDev)}
	case UpdateOperation:
		action := ui.ActionDowngrade
		if upgrade, _ := version.IsUpgrade(op.Initial.Version(), op.Target.Version()); upgrade {
			action = ui.ActionUpgrade
		}
		return ui.PackageRow{Action: action, Name: op.Initial.PrettyName(),
			From: FullPrettyVersion(op.Initial, true, DisplaySourceRefIfDev), To: FullPrettyVersion(op.Target, true, DisplaySourceRefIfDev)}
	case MarkAliasInstalledOperation:
		return ui.PackageRow{Action: ui.ActionAlias, Name: op.Package.PrettyName(), To: FullPrettyVersion(op.Package, true, DisplaySourceRefIfDev)}
	case MarkAliasUninstalledOperation:
		return ui.PackageRow{Action: ui.ActionAlias, Name: op.Package.PrettyName(), To: FullPrettyVersion(op.Package, true, DisplaySourceRefIfDev)}
	}
	return ui.PackageRow{}
}

func equalRefs(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

// The getFullPrettyVersion display modes, as PackageInterface::DISPLAY_*.
const (
	DisplaySourceRefIfDev = 0
	DisplaySourceRef      = 1
	DisplayDistRef        = 2
)

// FullPrettyVersion is getFullPrettyVersion: the pretty version with the reference of dev versions.
func FullPrettyVersion(pkg packages.Interface, truncate bool, mode int) string {
	data := pkg.Data()
	sourceType, distReference := deref(data.SourceType), deref(data.DistReference)
	if mode == DisplaySourceRefIfDev && (!pkg.IsDev() || sourceType != "hg" && sourceType != "git" && (sourceType != "" || distReference == "")) {
		return pkg.PrettyVersion()
	}
	var reference *string
	switch mode {
	case DisplaySourceRefIfDev:
		reference = data.DistReference
		if deref(data.SourceReference) != "" {
			reference = data.SourceReference
		}
	case DisplaySourceRef:
		reference = data.SourceReference
	default:
		reference = data.DistReference
	}
	if reference == nil {
		return pkg.PrettyVersion()
	}
	if truncate && len(*reference) == 40 && sourceType != "svn" {
		return pkg.PrettyVersion() + " " + (*reference)[:7]
	}
	return pkg.PrettyVersion() + " " + *reference
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// Transaction is the operations that turn the present packages into the result packages.
type Transaction struct {
	present      []packages.Interface
	result       []packages.Interface
	resultByName map[string][]packages.Interface
	operations   []Operation
}

// NewTransaction computes the operations from present to result. It fails when a package fails the
// security checks of ValidatingArrayLoader::validatePackage.
func NewTransaction(present, result []packages.Interface) (*Transaction, error) {
	for _, pkg := range concat(present, result) {
		if err := ValidateResolvedPackage(pkg); err != nil {
			return nil, err
		}
	}
	t := &Transaction{present: present, resultByName: map[string][]packages.Interface{}}
	t.setResultPackageMaps(result)
	t.operations = t.calculateOperations()
	return t, nil
}

// Operations lists the operations in the order they run.
func (t *Transaction) Operations() []Operation { return t.operations }

func comparePackagesForTransaction(a, b packages.Interface) int {
	if a.Name() == b.Name() {
		_, aAlias := a.(*packages.Alias)
		_, bAlias := b.(*packages.Alias)
		if aAlias != bAlias {
			if aAlias {
				return -1
			}
			return 1
		}
		return strings.Compare(b.Version(), a.Version())
	}
	return strings.Compare(b.Name(), a.Name())
}

func (t *Transaction) setResultPackageMaps(result []packages.Interface) {
	seen := map[packages.Interface]bool{}
	for _, pkg := range result {
		if !seen[pkg] {
			seen[pkg] = true
			t.result = append(t.result, pkg)
		}
		for _, name := range pkg.Names(true) {
			t.resultByName[name] = append(t.resultByName[name], pkg)
		}
	}
	phpsort.Usort(t.result, comparePackagesForTransaction)
	for _, list := range t.resultByName {
		phpsort.Usort(list, comparePackagesForTransaction)
	}
}

func (t *Transaction) providersInResult(link *packages.Link) []packages.Interface {
	return t.resultByName[link.Target]
}

func (t *Transaction) rootPackages() []packages.Interface {
	removed := map[packages.Interface]bool{}
	for _, pkg := range t.result {
		if removed[pkg] {
			continue
		}
		for _, link := range pkg.Links(packages.Require) {
			for _, require := range t.providersInResult(link) {
				if require != pkg {
					removed[require] = true
				}
			}
		}
	}
	var roots []packages.Interface
	for _, pkg := range t.result {
		if !removed[pkg] {
			roots = append(roots, pkg)
		}
	}
	return roots
}

func aliasKey(pkg packages.Interface) string { return pkg.Name() + "::" + pkg.Version() }

func (t *Transaction) calculateOperations() []Operation {
	var operations []Operation
	presentByName := map[string]packages.Interface{}
	var removeMap, removeAliasMap orderedMap[packages.Interface]
	presentAliases := map[string]bool{}
	for _, pkg := range t.present {
		if _, ok := pkg.(*packages.Alias); ok {
			presentAliases[aliasKey(pkg)] = true
			removeAliasMap.set(aliasKey(pkg), pkg)
			continue
		}
		presentByName[pkg.Name()] = pkg
		removeMap.set(pkg.Name(), pkg)
	}

	stack := t.rootPackages()
	visited := map[packages.Interface]bool{}
	processed := map[packages.Interface]bool{}
	for len(stack) > 0 {
		pkg := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if processed[pkg] {
			continue
		}
		if !visited[pkg] {
			visited[pkg] = true
			stack = append(stack, pkg)
			if alias, ok := pkg.(*packages.Alias); ok {
				stack = append(stack, alias.AliasOf())
			} else {
				for _, link := range pkg.Links(packages.Require) {
					stack = append(stack, t.providersInResult(link)...)
				}
			}
			continue
		}
		processed[pkg] = true
		if alias, ok := pkg.(*packages.Alias); ok {
			if presentAliases[aliasKey(pkg)] {
				removeAliasMap.delete(aliasKey(pkg))
			} else {
				operations = append(operations, MarkAliasInstalledOperation{alias})
			}
			continue
		}
		source, isPresent := presentByName[pkg.Name()]
		if !isPresent {
			operations = append(operations, InstallOperation{pkg})
		} else if needsUpdate(source, pkg) {
			operations = append(operations, UpdateOperation{source, pkg})
		}
		removeMap.delete(pkg.Name())
	}

	for _, name := range removeMap.keyList() {
		pkg, _ := removeMap.get(name)
		operations = append([]Operation{UninstallOperation{pkg}}, operations...)
	}
	for _, key := range removeAliasMap.keyList() {
		pkg, _ := removeAliasMap.get(key)
		operations = append(operations, MarkAliasUninstalledOperation{pkg.(*packages.Alias)})
	}
	return moveUninstallsToFront(movePluginsToFront(operations))
}

func needsUpdate(present, result packages.Interface) bool {
	if result.Version() != present.Version() ||
		!equalRefs(result.Data().DistReference, present.Data().DistReference) ||
		!equalRefs(result.Data().SourceReference, present.Data().SourceReference) {
		return true
	}
	a, b := result.Data(), present.Data()
	if a.Kind == packages.KindPackage || b.Kind == packages.KindPackage {
		return false
	}
	aReplacement, aHas := a.ReplacementPackage()
	bReplacement, bHas := b.ReplacementPackage()
	return a.IsAbandoned() != b.IsAbandoned() || aHas != bHas || aReplacement != bReplacement
}

func nonPlatformRequires(pkg packages.Interface) []string {
	var requires []string
	for _, link := range pkg.Links(packages.Require) {
		if !packages.IsPlatformPackage(link.Target) {
			requires = append(requires, link.Target)
		}
	}
	return requires
}

func intersects(names, list []string) bool {
	return slices.ContainsFunc(names, func(name string) bool { return slices.Contains(list, name) })
}

func movePluginsToFront(operations []Operation) []Operation {
	var dlNoDeps, dlWithDeps, pluginsNoDeps, pluginsWithDeps []Operation
	var dlRequires, pluginRequires []string
	moved := make([]bool, len(operations))
	for i := len(operations) - 1; i >= 0; i-- {
		var pkg packages.Interface
		switch op := operations[i].(type) {
		case InstallOperation:
			pkg = op.Package
		case UpdateOperation:
			pkg = op.Target
		default:
			continue
		}
		packageType := pkg.Data().PackageType()
		modifiesDownloads := false
		if extra := pkg.Data().Extra; packageType == "composer-plugin" && extra != nil {
			value, ok := extra.GetString("plugin-modifies-downloads")
			modifiesDownloads = ok && value == true
		}
		if modifiesDownloads || intersects(pkg.Names(true), dlRequires) {
			requires := nonPlatformRequires(pkg)
			if modifiesDownloads && len(requires) == 0 {
				dlNoDeps = append([]Operation{operations[i]}, dlNoDeps...)
			} else {
				dlRequires = append(dlRequires, requires...)
				dlWithDeps = append([]Operation{operations[i]}, dlWithDeps...)
			}
			moved[i] = true
			continue
		}
		isPlugin := packageType == "composer-plugin" || packageType == "composer-installer"
		if isPlugin || intersects(pkg.Names(true), pluginRequires) {
			requires := nonPlatformRequires(pkg)
			if isPlugin && len(requires) == 0 {
				pluginsNoDeps = append([]Operation{operations[i]}, pluginsNoDeps...)
			} else {
				pluginRequires = append(pluginRequires, requires...)
				pluginsWithDeps = append([]Operation{operations[i]}, pluginsWithDeps...)
			}
			moved[i] = true
		}
	}
	result := slices.Concat(dlNoDeps, dlWithDeps, pluginsNoDeps, pluginsWithDeps)
	for i, op := range operations {
		if !moved[i] {
			result = append(result, op)
		}
	}
	return result
}

func moveUninstallsToFront(operations []Operation) []Operation {
	var uninstalls, rest []Operation
	for _, op := range operations {
		switch op.(type) {
		case UninstallOperation, MarkAliasUninstalledOperation:
			uninstalls = append(uninstalls, op)
		default:
			rest = append(rest, op)
		}
	}
	return append(uninstalls, rest...)
}

var (
	leadingDash   = lazyregexp.New(`^[ \t\n\v\f\r]*-`)
	parentSegment = lazyregexp.New(`(?:^|[\\/])\.\.(?:[\\/]|\n?$)`)
)

// ValidateResolvedPackage is ValidatingArrayLoader::validatePackage: the security checks a resolved
// package must pass before it is locked or installed.
func ValidateResolvedPackage(pkg packages.Interface) error {
	data := pkg.Data()
	if data.Kind == packages.KindRoot {
		return nil
	}
	if _, ok := pkg.Repository().(*repository.Platform); ok {
		return nil
	}
	if err := packages.NamingError(pkg.Name(), false); err != "" {
		return fmt.Errorf("Invalid package found during dependency resolution, aborting: %s", err)
	}
	for _, field := range []struct {
		name  string
		value *string
	}{{"source.url", data.SourceURL}, {"source.reference", data.SourceReference}, {"dist.url", data.DistURL}, {"dist.reference", data.DistReference}} {
		if field.value != nil && leadingDash.MatchString(*field.value) {
			return fmt.Errorf(`%s has an invalid %s, it must not start with a "-": %s`, pkg.Name(), field.name, *field.value)
		}
	}
	if deref(data.SourceType) == "perforce" && data.SourceURL != nil && !packages.IsValidPerforcePort(*data.SourceURL) {
		return fmt.Errorf("%s has an invalid source.url, it must be a Perforce port of the form [tcp|ssl:][host:]port: %s", pkg.Name(), *data.SourceURL)
	}
	if data.Binaries != nil {
		for _, bin := range data.Binaries.Values() {
			if s := phpjson.ToString(bin); parentSegment.MatchString(s) {
				return fmt.Errorf(`%s has an invalid bin %s, it must not contain ".." path segments`, pkg.Name(), s)
			}
		}
	}
	return nil
}

// operationPackage is the package an operation shows: the target of an update.
func operationPackage(operation Operation) packages.Interface {
	switch op := operation.(type) {
	case InstallOperation:
		return op.Package
	case UpdateOperation:
		return op.Target
	case UninstallOperation:
		return op.Package
	case MarkAliasInstalledOperation:
		return op.Package
	case MarkAliasUninstalledOperation:
		return op.Package
	}
	panic("unknown operation")
}
