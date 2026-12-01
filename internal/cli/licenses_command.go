package cli

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/ui"
)

// runLicenses is LicensesCommand::execute: the root package's licenses, then each dependency's as a
// table, JSON or a count per license.
func runLicenses(c *Context) error {
	in, io := c.Input, c.IO
	io.Wording = PicoWording
	var view *reportView
	if format := in.OptionString("format"); drawsReports(io) && (format == "text" || format == "summary") {
		view = startReport(c, "licenses", "")
	}
	p, err := c.loadProject("licenses", false, nil)
	if err != nil {
		return err
	}
	if err := c.commandEvent(p); err != nil {
		return err
	}
	pkgs, err := licensedPackages(p, in.OptionBool("locked"), in.OptionBool("no-dev"))
	if err != nil {
		return err
	}
	slices.SortStableFunc(pkgs, func(a, b packages.Interface) int { return cmp.Compare(a.Name(), b.Name()) })

	root := p.Root
	switch format := in.OptionString("format"); format {
	case "text":
		if view != nil {
			drawLicenses(view, root, pkgs)
			return nil
		}
		io.Write("Name: <comment>" + ui.Sanitize(root.PrettyName()) + "</comment>")
		io.Write("Version: <comment>" + ui.Sanitize(fullPrettyVersion(root)) + "</comment>")
		io.Write("Licenses: <comment>" + ui.Sanitize(cmp.Or(strings.Join(licensesOf(root), ", "), "none")) + "</comment>")
		io.Write("Dependencies:")
		io.Write("")
		rows := [][]string{{"<info>Name</info>", "<info>Version</info>", "<info>Licenses</info>"}}
		for _, pkg := range pkgs {
			rows = append(rows, []string{
				ui.Sanitize(linkedName(pkg)),
				ui.Sanitize(ui.Escape(fullPrettyVersion(pkg))),
				ui.Sanitize(ui.Escape(cmp.Or(strings.Join(licensesOf(pkg), ", "), "none"))),
			})
		}
		for _, line := range ui.CompactTable(rows) {
			io.Write(line)
		}
	case "json":
		dependencies := phpjson.NewArray()
		for _, pkg := range pkgs {
			entry := phpjson.NewArray()
			entry.SetString("version", fullPrettyVersion(pkg))
			entry.SetString("license", phpList(licensesOf(pkg)))
			dependencies.SetString(pkg.PrettyName(), entry)
		}
		out := phpjson.NewArray()
		out.SetString("name", root.PrettyName())
		out.SetString("version", fullPrettyVersion(root))
		out.SetString("license", phpList(licensesOf(root)))
		out.SetString("dependencies", dependencies)
		encoded, err := jsonfile.Encode(out, jsonfile.DefaultIndent)
		if err != nil {
			return err
		}
		io.Write(ui.Sanitize(encoded))
	case "summary":
		counts := licenseCounts(pkgs)
		if view != nil {
			drawLicenseSummary(view, root, counts)
			return nil
		}
		table := ui.SymfonyTable{Headers: []string{"License", "Number of dependencies"}, StyleGuide: true}
		for _, count := range counts {
			table.Rows = append(table.Rows, []string{ui.Sanitize(ui.Escape(count.license)), strconv.Itoa(count.packages)})
		}
		for _, line := range table.Render() {
			io.Write(line)
		}
		io.Write("")
	default:
		return fmt.Errorf(`Unsupported format "%s".  See help for supported formats.`, format)
	}
	return nil
}

// licensedPackages are the installed packages, or with locked the locked ones, without the dev ones when
// noDev is set.
func licensedPackages(p *project.Project, locked, noDev bool) ([]packages.Interface, error) {
	if locked {
		if !p.IsLocked() {
			return nil, ui.Failure("Valid composer.json and composer.lock files are required to run this command with --locked",
				"Nothing is locked yet").WithTry("pico update").Err()
		}
		repo, err := p.LockedRepository(!noDev)
		if err != nil {
			return nil, err
		}
		return repo.Packages()
	}
	pkgs, err := p.Local.Packages()
	if err != nil || !noDev {
		return slices.Clone(pkgs), err
	}
	return repository.FilterRequiredPackages(pkgs, p.Root, false), nil
}

// licensesOf is getLicense for a CompletePackageInterface, and none for a plain package.
func licensesOf(pkg packages.Interface) []string {
	if !isComplete(pkg) {
		return nil
	}
	return phpStrings(pkg.Data().License)
}

func phpList(values []string) *phpjson.Array {
	list := phpjson.NewArray()
	for _, value := range values {
		list.Append(value)
	}
	return list
}

type licenseCount struct {
	license  string
	packages int
}

// licenseCounts is the summary's count of packages per license, the most used first. A package without
// a license counts as "none".
func licenseCounts(pkgs []packages.Interface) []licenseCount {
	var counts []licenseCount
	for _, pkg := range pkgs {
		licenses := licensesOf(pkg)
		if len(licenses) == 0 {
			licenses = []string{"none"}
		}
		for _, license := range licenses {
			i := slices.IndexFunc(counts, func(count licenseCount) bool { return count.license == license })
			if i < 0 {
				counts = append(counts, licenseCount{license: license})
				i = len(counts) - 1
			}
			counts[i].packages++
		}
	}
	slices.SortStableFunc(counts, func(a, b licenseCount) int { return cmp.Compare(b.packages, a.packages) })
	return counts
}

// drawLicenses is the text format in Pico's design: each dependency with its version and licenses in a
// panel, then the project's license and the counts.
func drawLicenses(view *reportView, root packages.Interface, pkgs []packages.Interface) {
	defer view.flush()
	view.addSummary(projectLicense(root))
	if len(pkgs) == 0 {
		view.card(ui.Card{Tone: ui.ToneNote, Title: "No dependencies installed", Try: []string{"pico install"}})
		return
	}
	var rows []reportRow
	unlicensed := 0
	for _, pkg := range pkgs {
		licenses := licensesOf(pkg)
		if len(licenses) == 0 {
			unlicensed++
		}
		rows = append(rows, reportRow{cells: []string{"<pico-name>" + ui.Sanitize(linkedName(pkg)) + "</pico-name>",
			"<pico-muted>" + ui.Escape(ui.Sanitize(fullPrettyVersion(pkg))) + "</pico-muted>", licenseText(licenses)}})
	}
	view.section("Dependencies ("+strconv.Itoa(len(pkgs))+")", rows)
	view.addSummary(count(len(licenseCounts(pkgs)), "license"))
	if unlicensed > 0 {
		view.addSummary("<pico-warning>" + strconv.Itoa(unlicensed) + " without a license</pico-warning>")
	}
}

// drawLicenseSummary is the summary format in Pico's design: each license and how many packages use it.
func drawLicenseSummary(view *reportView, root packages.Interface, counts []licenseCount) {
	var rows []reportRow
	for _, c := range counts {
		rows = append(rows, reportRow{cells: []string{licenseText([]string{c.license}), "<pico-muted>" + count(c.packages, "package") + "</pico-muted>"}})
	}
	view.section("Licenses", rows)
	view.addSummary(projectLicense(root), count(len(counts), "license"))
	view.flush()
}

// projectLicense names the project and its license for the summary line.
func projectLicense(root packages.Interface) string {
	return "<pico-name>" + ui.Escape(ui.Sanitize(root.PrettyName())) + "</pico-name> is " + licenseText(licensesOf(root))
}

// copyleft matches the licenses whose terms reach the code that uses them.
var copyleft = lazyregexp.New(`^(A|L)?GPL-`)

// licenseText joins licenses, with none in a warning color.
func licenseText(licenses []string) string {
	if len(licenses) == 0 || len(licenses) == 1 && licenses[0] == "none" {
		return "<pico-warning>none</pico-warning>"
	}
	texts := make([]string, len(licenses))
	for i, license := range licenses {
		texts[i] = ui.Escape(ui.Sanitize(license))
		if copyleft.MatchString(license) {
			texts[i] = "<pico-warning>" + texts[i] + "</pico-warning>"
		}
	}
	return strings.Join(texts, ", ")
}
