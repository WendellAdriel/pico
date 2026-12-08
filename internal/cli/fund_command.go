package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/ui"
)

var githubProfile = lazyregexp.New(`^https://github.com/([^/]+)$`)

// fundingLink is one funding URL and the packages of a vendor that publish it.
type fundingLink struct {
	url      string
	packages []string
}

// vendorFunding is a vendor's funding links, in the order they were found.
type vendorFunding struct {
	vendor string
	links  []fundingLink
}

// runFund is FundCommand::execute: the funding links of the installed packages, read from each one's
// default branch when a repository has it, and from the installed version otherwise.
func runFund(c *Context) error {
	io := c.IO
	io.Wording = PicoWording
	var view *reportView
	if drawsReports(io) && c.Input.OptionString("format") == "text" {
		view = startReport(c, "fund", "")
	}
	p, err := c.loadProject("fund", false, nil)
	if err != nil {
		return err
	}
	installed, err := p.Local.Packages()
	if err != nil {
		return err
	}
	toLoad := map[string]bool{}
	var wanted []repository.Wanted
	for _, pkg := range installed {
		if _, alias := pkg.(*packages.Alias); alias || toLoad[pkg.Name()] {
			continue
		}
		toLoad[pkg.Name()] = true
		wanted = append(wanted, repository.Wanted{Name: pkg.Name()})
	}
	result, err := repository.NewComposite(p.Repos.Repositories()...).LoadPackages(repository.LoadRequest{
		Names: wanted, Acceptable: map[string]bool{"dev": true},
	})
	if err != nil {
		return err
	}

	var fundings []vendorFunding
	for _, pkg := range result.Packages {
		if _, alias := pkg.(*packages.Alias); !alias && isComplete(pkg) && pkg.Data().IsDefaultBranch && pkg.Data().Funding.Len() > 0 && toLoad[pkg.Name()] {
			fundings = insertFunding(fundings, pkg)
			delete(toLoad, pkg.Name())
		}
	}
	for _, pkg := range installed {
		if _, alias := pkg.(*packages.Alias); alias || !toLoad[pkg.Name()] {
			continue
		}
		if isComplete(pkg) && pkg.Data().Funding.Len() > 0 {
			fundings = insertFunding(fundings, pkg)
		}
	}
	slices.SortStableFunc(fundings, func(a, b vendorFunding) int { return strings.Compare(a.vendor, b.vendor) })

	format := c.Input.OptionString("format")
	if format != "text" && format != "json" {
		io.WriteError(fmt.Sprintf(`Unsupported format "%s". See help for supported formats.`, ui.Escape(format)))
		return &ExitError{Code: 1}
	}
	switch {
	case format == "json":
		encoded, err := jsonfile.Encode(fundingJSON(fundings), jsonfile.DefaultIndent)
		if err != nil {
			return err
		}
		io.Write(encoded)
	case view != nil:
		drawFunding(view, fundings)
	case len(fundings) > 0:
		io.Write("The following packages were found in your dependencies which publish funding information:")
		prev := ""
		for _, vendor := range fundings {
			io.Write("")
			io.Write("<comment>" + vendor.vendor + "</comment>")
			for _, link := range vendor.links {
				if line := "  <info>" + strings.Join(link.packages, ", ") + "</info>"; line != prev {
					io.Write(line)
					prev = line
				}
				io.Write("    <href=" + ui.Escape(link.url) + ">" + ui.Escape(link.url) + "</>")
			}
		}
		io.Write("")
		io.Write("Please consider following these links and sponsoring the work of package authors!")
		io.Write("Thank you!")
	default:
		io.Write("No funding links were found in your package dependencies. This doesn't mean they don't need your support!")
	}
	return nil
}

// insertFunding is insertFundingData: each of pkg's funding URLs under its vendor, a GitHub profile
// turned into its sponsors page. Entries without a URL are skipped.
func insertFunding(fundings []vendorFunding, pkg packages.Interface) []vendorFunding {
	parts := strings.Split(pkg.PrettyName(), "/")
	vendor, name := parts[0], parts[1]
	for _, option := range pkg.Data().Funding.Values() {
		entry, _ := option.(*phpjson.Array)
		if entry == nil {
			continue
		}
		rawURL, _ := entry.GetString("url")
		url := phpjson.ToString(rawURL)
		if !phpjson.Truthy(rawURL) {
			continue
		}
		if kind, _ := entry.GetString("type"); kind == "github" {
			if m := githubProfile.FindStringSubmatch(url); m != nil {
				url = "https://github.com/sponsors/" + m[1]
			}
		}
		v := slices.IndexFunc(fundings, func(f vendorFunding) bool { return f.vendor == vendor })
		if v < 0 {
			fundings = append(fundings, vendorFunding{vendor: vendor})
			v = len(fundings) - 1
		}
		links := fundings[v].links
		l := slices.IndexFunc(links, func(link fundingLink) bool { return link.url == url })
		if l < 0 {
			links = append(links, fundingLink{url: url})
			l = len(links) - 1
		}
		links[l].packages = append(links[l].packages, name)
		fundings[v].links = links
	}
	return fundings
}

func fundingJSON(fundings []vendorFunding) *phpjson.Array {
	out := phpjson.NewArray()
	for _, vendor := range fundings {
		links := phpjson.NewArray()
		for _, link := range vendor.links {
			links.SetString(link.url, phpjson.StringList(link.packages))
		}
		out.SetString(vendor.vendor, links)
	}
	return out
}

// drawFunding is the text format in Pico's design: a panel per vendor with each package's funding links,
// then a count.
func drawFunding(view *reportView, fundings []vendorFunding) {
	defer view.flush()
	if len(fundings) == 0 {
		view.card(ui.Card{Tone: ui.ToneNote, Title: "No funding links found", Body: []string{"No installed package publishes one, but their authors may still need support."}})
		return
	}
	funded := map[string]bool{}
	for _, vendor := range fundings {
		var rows []reportRow
		prev := ""
		for _, link := range vendor.links {
			names := strings.Join(link.packages, ", ")
			for _, name := range link.packages {
				funded[vendor.vendor+"/"+name] = true
			}
			// Links of the same packages share one name, as in the text format.
			cell := ""
			if names != prev {
				cell, prev = "<pico-name>"+ui.Escape(names)+"</pico-name>", names
			}
			rows = append(rows, reportRow{cells: []string{cell, "<href=" + ui.Escape(link.url) + "><pico-accent>" + ui.Escape(link.url) + "</pico-accent></>"}, wrap: true})
		}
		view.section(vendor.vendor, rows)
	}
	view.addSummary(ui.Count(len(funded), "package")+" from "+ui.Count(len(fundings), "vendor")+" accept funding",
		"<pico-muted>thank you for supporting them</pico-muted>")
}
