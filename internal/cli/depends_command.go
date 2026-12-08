package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

func runDepends(c *Context) error   { return runDependents(c, false) }
func runProhibits(c *Context) error { return runDependents(c, true) }

// runDependents is BaseDependencyCommand::doExecute: depends lists what requires a package, and prohibits
// (inverted) what keeps a version of it from installing.
func runDependents(c *Context, inverted bool) error {
	in, io := c.Input, c.IO
	io.Wording = PicoWording
	var view *reportView
	if drawsReports(io) {
		detail := in.ArgumentString("package")
		if v, ok := in.Argument("version").(string); ok {
			detail += " " + v
		}
		view = startReport(c, c.Command.Name, detail)
	}
	facts := c.platformProbe()
	p, err := c.loadProject(c.Command.Name, false, facts)
	if err != nil {
		return err
	}
	if err := c.commandEvent(p); err != nil {
		return err
	}
	installed, err := dependencyRepository(c, p)
	if installed == nil || err != nil {
		return err
	}

	needle := in.ArgumentString("package")
	textConstraint, hasConstraint := in.Argument("version").(string)
	if !hasConstraint {
		textConstraint = "*"
	}
	found, err := installed.FindPackagesWithReplacersAndProviders(needle, nil)
	if err != nil {
		return err
	}
	if len(found) == 0 {
		return ui.Failure(fmt.Sprintf(`Could not find package "%s" in your project`, needle),
			ui.Escape(needle+" is not in this project")).WithTry("<pico-name>pico show</pico-name> <pico-muted>lists the installed packages</pico-muted>").Err()
	}
	parsed, err := version.ParseConstraints(textConstraint)
	if err != nil {
		return err
	}
	matched, err := installed.FindPackage(needle, parsed)
	if err != nil {
		return err
	}
	switch {
	case matched == nil:
		if err := addUninstalled(c, p, installed, needle, textConstraint, parsed); err != nil {
			return err
		}
	case packages.IsPlatformPackage(needle):
		notice := ""
		if extra := matched.Data().Extra; extra != nil {
			if value, ok := extra.GetString("config.platform"); ok && value == true {
				notice = " (version provided by config.platform)"
			}
		}
		found := ui.Escape(needle + " " + matched.PrettyVersion())
		if notice != "" {
			found += " <pico-muted>from config.platform</pico-muted>"
		}
		io.Notify(ui.Normal, ui.Note(fmt.Sprintf(`<info>Package "%s %s" found in version "%s"%s.</info>`, ui.Escape(needle), ui.Escape(textConstraint), ui.Escape(matched.PrettyVersion()), notice),
			"Found "+found))
	case inverted:
		if view != nil {
			view.card(ui.Card{Tone: ui.ToneSuccess, Title: ui.Escape(needle + " " + matched.PrettyVersion() + " is installed"),
				Body: []string{"Nothing prevents it, since it is already in the project."},
				Try:  []string{"<pico-name>pico why " + ui.Escape(needle) + "</pico-name>  <pico-muted>shows what requires it</pico-muted>"}})
			view.flush()
			return nil
		}
		io.Write(fmt.Sprintf("<comment>Package \"%s\" %s is already installed! To find out why, run `composer why %[1]s`</comment>", ui.Escape(needle), ui.Escape(matched.PrettyVersion())))
		return nil
	}

	// A replaced package is where an inverted lookup really starts.
	needles := []string{needle}
	if inverted {
		for _, pkg := range found {
			for _, link := range pkg.Links(packages.Replace) {
				needles = append(needles, link.Target)
			}
		}
	}
	var constraint version.Constraint
	if textConstraint != "*" {
		constraint = parsed
	}
	tree := in.OptionBool("tree")
	results, err := installed.GetDependents(needles, constraint, inverted, tree || in.OptionBool("recursive"))
	if err != nil {
		return err
	}

	code := 0
	if inverted {
		code = 1
	}
	switch {
	case len(results) == 0:
		extra := ""
		if constraint != nil {
			not := ""
			if inverted {
				not = "not "
			}
			extra = " in versions " + not + "matching " + ui.Escape(textConstraint)
		}
		title := "Nothing installed depends on " + ui.Escape(needle)
		if inverted {
			title = "Nothing installed prevents " + ui.Escape(needle+" "+textConstraint)
		}
		io.Notify(ui.Normal, ui.Note(fmt.Sprintf(`<info>There is no installed package depending on "%s"%s</info>`, ui.Escape(needle), extra), title))
		code = 1 - code
	case tree && view != nil:
		drawDependentsTree(view, p, found[0], results)
	case tree:
		writeDependentsTree(io, found[0], results)
	case view != nil:
		drawDependents(view, p, needle, textConstraint, inverted, results)
	default:
		writeDependentsTable(io, results)
	}

	if inverted && hasConstraint && !packages.IsPlatformPackage(needle) {
		command := "update"
		if slices.ContainsFunc(p.Root.Links(packages.Require), func(link *packages.Link) bool { return link.Target == needle }) {
			command = "require"
		}
		if slices.ContainsFunc(p.Root.Links(packages.DevRequire), func(link *packages.Link) bool { return link.Target == needle }) {
			command = "require --dev"
		}
		hint := ui.Note(ui.Escape(fmt.Sprintf("Not finding what you were looking for? Try calling `composer %s \"%s:%s\" --dry-run` to get another view on the problem.", command, needle, textConstraint)),
			"Not what you expected?", "A dry run shows what the solver would do.").WithTry(ui.Escape(fmt.Sprintf(`pico %s "%s:%s" --dry-run`, command, needle, textConstraint)))
		if view != nil {
			view.card(hint.Card)
		} else {
			io.Notify(ui.Normal, hint)
		}
	}
	if view != nil {
		view.flush()
	}
	if code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}

// dependencyRepository is the root package with the installed or, with --locked, the locked packages, and
// the platform. It is nil after the warning that nothing is installed.
func dependencyRepository(c *Context, p *project.Project) (*repository.Installed, error) {
	root, err := repository.NewRootPackage(packages.Clone(p.Root))
	if err != nil {
		return nil, err
	}
	if c.Input.OptionBool("locked") {
		if !p.IsLocked() {
			return nil, ui.Failure("A valid composer.lock file is required to run this command with --locked",
				"Nothing is locked yet").WithTry("pico update").Err()
		}
		locked, err := p.LockedRepository(true)
		if err != nil {
			return nil, err
		}
		platform, err := p.LockedPlatformRepository()
		if err != nil {
			return nil, err
		}
		return repository.NewInstalled(root, locked, platform)
	}
	local, err := p.Local.Packages()
	if err != nil {
		return nil, err
	}
	if len(local) == 0 && (len(p.Root.Links(packages.Require)) > 0 || len(p.Root.Links(packages.DevRequire)) > 0) {
		if drawsReports(c.IO) {
			c.IO.Notify(ui.Normal, ui.Warning(composerNoDependencies, "Nothing is installed yet", ui.Escape(ui.ManifestName())+" lists packages, but vendor/ doesn't have them.").
				WithTry("pico install", "<pico-name>pico "+c.Command.Name+" --locked</pico-name> <pico-muted>reads the lock file instead</pico-muted>"))
		} else {
			c.IO.Write(composerNoDependencies)
		}
		return nil, &ExitError{Code: 1}
	}
	platform, _, err := p.PlatformRepository()
	if err != nil {
		return nil, err
	}
	return repository.NewInstalled(root, p.Local, platform)
}

// addUninstalled adds the version asked about when none is installed, from the project's repositories or
// as a platform package at the constraint's lower bound, so why-not can check it against what is.
func addUninstalled(c *Context, p *project.Project, installed *repository.Installed, needle, textConstraint string, constraint version.Constraint) error {
	match, err := repository.NewComposite(p.Repos.Repositories()...).FindPackage(needle, constraint)
	if err != nil {
		return err
	}
	var pkg packages.Interface
	switch {
	case match != nil:
		pkg = packages.Clone(match)
	case packages.IsPlatformPackage(needle):
		// Composer compares the bound with a new Bound::zero() object, which never matches.
		lower := constraint.LowerBound().Version
		pkg = packages.New(packages.KindPackage, needle, lower, lower)
	default:
		c.IO.Notify(ui.Normal, ui.Warning(fmt.Sprintf(`<error>Package "%s" could not be found with constraint "%s", results below will most likely be incomplete.</error>`, ui.Escape(needle), ui.Escape(textConstraint)),
			"No "+ui.Escape(needle+" "+textConstraint)+" in the repositories", "The results below may be incomplete."))
		return nil
	}
	added := repository.NewInstalledArray()
	if err := added.AddPackage(pkg); err != nil {
		return err
	}
	return installed.AddRepository(added)
}

// writeDependentsTable is printTable.
func writeDependentsTable(io *ui.IO, results []repository.Dependent) {
	var table [][]string
	for _, result := range dependentRows(results) {
		version := result.Package.PrettyVersion()
		if version == packages.RootPackageDefaultPrettyVersion {
			version = "-"
		}
		table = append(table, []string{linkedName(result.Package), ui.Escape(version), ui.Escape(result.Link.Description),
			ui.Escape(fmt.Sprintf("%s (%s)", result.Link.Target, result.Link.PrettyConstraint))})
	}
	for _, line := range ui.CompactTable(table) {
		io.Write(line)
	}
}

// dependentRows is printTable's order: each level of results above the one it depends on, a link listed
// once.
func dependentRows(results []repository.Dependent) []repository.Dependent {
	var rows []repository.Dependent
	listed := map[string]bool{}
	for len(results) > 0 {
		var level, queue []repository.Dependent
		for _, result := range results {
			key := result.Link.String()
			if listed[key] {
				continue
			}
			listed[key] = true
			level = append(level, result)
			queue = append(queue, result.Children...)
		}
		results = queue
		rows = append(level, rows...)
	}
	return rows
}

// writeDependentsTree is the --tree output: the package, then printTree's nested lines.
func writeDependentsTree(io *ui.IO, root packages.Interface, results []repository.Dependent) {
	description := ""
	if isComplete(root) {
		description = phpjson.Deref(root.Data().Description)
	}
	io.Write(fmt.Sprintf("<info>%s</info> %s %s", ui.Escape(root.PrettyName()), ui.Escape(root.PrettyVersion()), ui.Escape(description)))
	writeTreeLevel(io, results, "", 1)
}

// writeTreeLevel is printTree. Without colors, the branches print in ASCII.
func writeTreeLevel(io *ui.IO, results []repository.Dependent, prefix string, level int) {
	for i, result := range results {
		color := treeColors[level%len(treeColors)]
		prevColor := treeColors[(level-1)%len(treeColors)]
		last := i == len(results)-1
		pkg, link := result.Package, result.Link
		version := pkg.PrettyVersion()
		if version == packages.RootPackageDefaultPrettyVersion {
			version = ""
		}
		branch, indent := "├──", "│  "
		if last {
			branch, indent = "└──", "   "
		}
		packageText := strings.TrimRight(fmt.Sprintf("<fg=%s>%s</> %s", color, linkedName(pkg), ui.Escape(version)), " ")
		linkText := fmt.Sprintf("%s <fg=%s>%s</> %s", ui.Escape(link.Description), prevColor, ui.Escape(link.Target), ui.Escape(link.PrettyConstraint))
		circular := ""
		if result.Stopped {
			circular = "(circular dependency aborted here)"
		}
		line := strings.TrimRight(fmt.Sprintf("%s%s%s (%s) %s", prefix, branch, packageText, linkText, circular), " ")
		if !io.Decorated() {
			line = undecoratedTree.Replace(line)
		}
		io.Write(line)
		if !result.Stopped {
			writeTreeLevel(io, result.Children, prefix+indent, level+1)
		}
	}
}

// linkedName is the package name linked to its source or homepage, when it has one.
func linkedName(pkg packages.Interface) string {
	name := ui.Escape(pkg.PrettyName())
	if url := packages.ViewSourceOrHomepageURL(pkg); url != nil {
		return "<href=" + ui.Escape(*url) + ">" + name + "</>"
	}
	return name
}

// drawDependents shows the dependents in a panel: each package with the link that ties it to the needle,
// the root shown as the project file, then a count.
func drawDependents(view *reportView, p *project.Project, needle, textConstraint string, inverted bool, results []repository.Dependent) {
	title := "Why " + needle + " is installed"
	if inverted {
		title = "What prevents " + needle + " " + textConstraint
	}
	var rows []reportRow
	for _, result := range dependentRows(results) {
		rows = append(rows, reportRow{cells: dependentCells(p, result)})
	}
	view.section(title, rows)
	if inverted {
		view.addSummary(ui.Count(len(rows), "blocker"))
	} else {
		view.addSummary(ui.Count(len(rows), "requirement"))
	}
}

// dependentCells are a dependent's name, version and link, the root shown as the project file.
func dependentCells(p *project.Project, result repository.Dependent) []string {
	name := "<pico-name>" + linkedName(result.Package) + "</pico-name>"
	version := "<pico-muted>" + ui.Escape(result.Package.PrettyVersion()) + "</pico-muted>"
	if result.Package.Name() == p.Root.Name() {
		name, version = "<pico-accent>"+ui.Escape(ui.ManifestName())+"</pico-accent>", ""
	}
	link := "<pico-muted>" + ui.Escape(result.Link.Description) + "</pico-muted> " + ui.Escape(result.Link.Target+" "+result.Link.PrettyConstraint)
	return []string{name, version, link}
}

// drawDependentsTree shows the dependents as a tree in a panel titled with the package: each branch the
// package that requires the one above it, a loop cut where it would repeat.
func drawDependentsTree(view *reportView, p *project.Project, root packages.Interface, results []repository.Dependent) {
	branch, last, pipe := "├─ ", "╰─ ", "│  "
	if view.io.ASCII {
		branch, last, pipe = "|- ", "`- ", "|  "
	}
	var lines []string
	if isComplete(root) && phpjson.Deref(root.Data().Description) != "" {
		lines = append(lines, "<pico-muted>"+ui.Escape(phpjson.Deref(root.Data().Description))+"</pico-muted>")
	}
	var draw func(results []repository.Dependent, prefix string)
	draw = func(results []repository.Dependent, prefix string) {
		for i, result := range results {
			connector, next := branch, pipe
			if i == len(results)-1 {
				connector, next = last, "   "
			}
			cells := dependentCells(p, result)
			line := prefix + "<pico-muted>" + connector + "</pico-muted>" + strings.Join(slices.DeleteFunc(cells, func(c string) bool { return c == "" }), " ")
			if result.Stopped {
				line += " <pico-warning>circular</pico-warning>"
			}
			lines = append(lines, line)
			if !result.Stopped {
				draw(result.Children, prefix+"<pico-muted>"+next+"</pico-muted>")
			}
		}
	}
	draw(results, "")
	view.textSection(root.PrettyName()+" "+root.PrettyVersion(), lines)
}

// composerNoDependencies is depends' warning when vendor/ lacks the packages composer.json requires.
const composerNoDependencies = "<warning>No dependencies installed. Try running composer install or update, or use --locked.</warning>"
