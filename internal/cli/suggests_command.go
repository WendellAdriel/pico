package cli

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Output modes, as SuggestedPackagesReporter::MODE_* combines them.
const (
	suggestList         = 1
	suggestByPackage    = 2
	suggestBySuggestion = 4
)

var controlCharacters = lazyregexp.New(`[\x00-\x1F\x7F]`)

// suggestion is one package's suggestion of another, with the reason it gives.
type suggestion struct {
	source, target, reason string
}

// keyedSuggestions groups suggestions under one name, each later suggestion of the same pair replacing
// the reason in place, as PHP's nested array keys do.
type keyedSuggestions struct {
	name    string
	entries []suggestion
}

// runSuggests is SuggestsCommand::execute: the suggestions of the root and its direct dependencies, or
// with --all or package names, of every package or the ones named.
func runSuggests(c *Context) error {
	in, io := c.Input, c.IO
	io.Wording = PicoWording
	var view *reportView
	if drawsReports(io) && !in.OptionBool("list") {
		named, _ := in.Argument("packages").([]string)
		view = startReport(c, "suggests", strings.Join(named, " "))
	}
	facts := project.StartPlatformProbe(c.Ctx, environOf(c.Env), c.Env.Getenv)
	p, err := c.loadProject("suggests", false, facts)
	if err != nil {
		return err
	}
	installed, validation, err := suggestsRepositories(p, in.OptionBool("no-dev"))
	if err != nil {
		return err
	}
	filter, _ := in.Argument("packages").([]string)
	if err := checkSuggestsFilter(io, installed, validation, filter); err != nil {
		return err
	}

	pkgs, err := installed.Packages()
	if err != nil {
		return err
	}
	normalized := lowerAll(filter)
	var suggestions []suggestion
	for _, pkg := range append(pkgs, p.Root) {
		if len(normalized) > 0 && !slices.Contains(normalized, pkg.Name()) {
			continue
		}
		suggestions = append(suggestions, suggestionsOf(pkg)...)
	}

	mode := suggestByPackage
	if in.OptionBool("by-suggestion") {
		mode = suggestBySuggestion
	}
	if in.OptionBool("by-package") {
		mode |= suggestByPackage
	}
	if in.OptionBool("list") {
		mode = suggestList
	}
	var onlyDependentsOf packages.Interface
	if len(normalized) == 0 && !in.OptionBool("all") {
		onlyDependentsOf = p.Root
	}
	if view != nil {
		drawSuggestions(view, suggestions, mode, pkgs, onlyDependentsOf)
		return nil
	}
	return writeSuggestions(io, suggestions, mode, pkgs, onlyDependentsOf)
}

// suggestsRepositories are the root, the platform and the locked or, without a lock, the installed
// packages. validation also holds the dev packages --no-dev leaves out, to tell them from missing ones.
func suggestsRepositories(p *project.Project, noDev bool) (installed, validation *repository.Installed, err error) {
	root, err := repository.NewRootPackage(packages.Clone(p.Root))
	if err != nil {
		return nil, nil, err
	}
	if !p.IsLocked() {
		platform, _, err := p.PlatformRepository()
		if err != nil {
			return nil, nil, err
		}
		installed, err = repository.NewInstalled(root, platform, p.Local)
		return installed, installed, err
	}
	platform, err := p.LockedPlatformRepository()
	if err != nil {
		return nil, nil, err
	}
	locked, err := p.LockedRepository(!noDev)
	if err != nil {
		return nil, nil, err
	}
	if installed, err = repository.NewInstalled(root, platform, locked); err != nil || !noDev {
		return installed, installed, err
	}
	all, err := p.LockedRepository(true)
	if err != nil {
		return nil, nil, err
	}
	validation, err = repository.NewInstalled(all)
	return installed, validation, err
}

// checkSuggestsFilter fails when a package named on the command line is not installed, or --no-dev
// leaves it out.
func checkSuggestsFilter(io *ui.IO, installed, validation *repository.Installed, filter []string) error {
	var missing, excluded []string
	for _, name := range filter {
		if found, err := installed.FindPackages(name, nil); err != nil || len(found) > 0 {
			if err != nil {
				return err
			}
			continue
		}
		found, err := validation.FindPackages(name, nil)
		if err != nil {
			return err
		}
		if len(found) > 0 {
			excluded = append(excluded, name)
		} else {
			missing = append(missing, name)
		}
	}
	quoted := func(names []string) string { return `"` + strings.Join(names, `", "`) + `"` }
	var errors []ui.Notice
	if len(missing) == 1 {
		errors = append(errors, ui.Failure(`<error>Package "`+missing[0]+`" is not installed.</error>`, ui.Escape(missing[0]+" is not installed")))
	} else if len(missing) > 1 {
		errors = append(errors, ui.Failure("<error>Packages "+quoted(missing)+" are not installed.</error>", ui.Escape(strings.Join(missing, ", ")+" are not installed")))
	}
	if len(excluded) == 1 {
		errors = append(errors, ui.Failure(`<error>Package "`+excluded[0]+`" is excluded by --no-dev.</error>`, ui.Escape(excluded[0]+" is a dev package"), "--no-dev leaves it out."))
	} else if len(excluded) > 1 {
		errors = append(errors, ui.Failure("<error>Packages "+quoted(excluded)+" are excluded by --no-dev.</error>", ui.Escape(strings.Join(excluded, ", ")+" are dev packages"), "--no-dev leaves them out."))
	}
	if len(errors) == 0 {
		return nil
	}
	for _, notice := range errors {
		io.Notify(ui.Normal, notice)
	}
	return &ExitError{Code: 1}
}

// suggestionsOf is addSuggestionsFromPackage.
func suggestionsOf(pkg packages.Interface) []suggestion {
	suggests := pkg.Data().Suggests
	var out []suggestion
	for _, key := range suggests.Keys() {
		reason, _ := suggests.Get(key)
		out = append(out, suggestion{source: pkg.PrettyName(), target: key.String(), reason: phpjson.ToString(reason)})
	}
	return out
}

// filterSuggestions is getFilteredSuggestions: it drops suggestions another installed package already
// provides and, with onlyDependentsOf, those not made by it or its direct requirements.
func filterSuggestions(suggestions []suggestion, installed []packages.Interface, onlyDependentsOf packages.Interface) []suggestion {
	providers := map[string][]string{}
	if len(suggestions) > 0 {
		for _, pkg := range installed {
			for _, name := range pkg.Names(true) {
				providers[name] = append(providers[name], pkg.Name())
			}
		}
	}
	var sources []string
	if onlyDependentsOf != nil {
		for _, link := range append(slices.Clone(onlyDependentsOf.Links(packages.Require)), onlyDependentsOf.Links(packages.DevRequire)...) {
			sources = append(sources, link.Target)
		}
		sources = append(sources, onlyDependentsOf.Name())
	}
	var kept []suggestion
	for _, s := range suggestions {
		providedByOthers := slices.ContainsFunc(providers[s.target], func(provider string) bool { return provider != strings.ToLower(s.source) })
		if providedByOthers || len(sources) > 0 && !slices.Contains(sources, s.source) {
			continue
		}
		kept = append(kept, s)
	}
	return kept
}

// groupSuggestions keys suggestions by source or target, sorted by that name.
func groupSuggestions(suggestions []suggestion, byTarget bool) []keyedSuggestions {
	var groups []keyedSuggestions
	for _, s := range suggestions {
		name, other := s.source, s.target
		if byTarget {
			name, other = s.target, s.source
		}
		g := slices.IndexFunc(groups, func(group keyedSuggestions) bool { return group.name == name })
		if g < 0 {
			groups = append(groups, keyedSuggestions{name: name})
			g = len(groups) - 1
		}
		entry := slices.IndexFunc(groups[g].entries, func(e suggestion) bool {
			if byTarget {
				return e.source == other
			}
			return e.target == other
		})
		if entry < 0 {
			groups[g].entries = append(groups[g].entries, s)
		} else {
			groups[g].entries[entry].reason = s.reason
		}
	}
	slices.SortStableFunc(groups, func(a, b keyedSuggestions) int { return cmp.Compare(a.name, b.name) })
	return groups
}

// writeSuggestions is SuggestedPackagesReporter::output.
func writeSuggestions(io *ui.IO, all []suggestion, mode int, installed []packages.Interface, onlyDependentsOf packages.Interface) error {
	suggestions := filterSuggestions(all, installed, onlyDependentsOf)
	suggesters, suggested := groupSuggestions(suggestions, false), groupSuggestions(suggestions, true)
	if mode&suggestList != 0 {
		for _, group := range suggested {
			io.Write("<info>" + group.name + "</info>")
		}
		return nil
	}
	line := func(name, reason string) {
		if reason != "" && reason != "0" {
			io.Write(" - <info>" + name + "</info>: " + escapeSuggestion(reason))
		} else {
			io.Write(" - <info>" + name + "</info>")
		}
	}
	if mode&suggestByPackage != 0 {
		for _, group := range suggesters {
			io.Write("<comment>" + group.name + "</comment> suggests:")
			for _, s := range group.entries {
				line(s.target, s.reason)
			}
			io.Write("")
		}
	}
	if mode&suggestBySuggestion != 0 {
		if mode&suggestByPackage != 0 {
			io.Write(strings.Repeat("-", 78))
		}
		for _, group := range suggested {
			io.Write("<comment>" + group.name + "</comment> is suggested by:")
			for _, s := range group.entries {
				line(s.source, s.reason)
			}
			io.Write("")
		}
	}
	if onlyDependentsOf != nil {
		if diff := len(filterSuggestions(all, installed, nil)) - len(suggestions); diff != 0 {
			io.Write("<info>" + strconv.Itoa(diff) + " additional suggestions</info> by transitive dependencies can be shown with <info>--all</info>")
		}
	}
	return nil
}

// drawSuggestions shows the suggestions in Pico's design: a panel per suggesting package, or per suggested
// one with --by-suggestion, a count, and a card for the suggestions of indirect dependencies.
func drawSuggestions(view *reportView, all []suggestion, mode int, installed []packages.Interface, onlyDependentsOf packages.Interface) {
	defer view.flush()
	suggestions := filterSuggestions(all, installed, onlyDependentsOf)
	if len(suggestions) == 0 {
		view.card(ui.Card{Tone: ui.ToneSuccess, Title: "Nothing to suggest", Body: []string{"No package suggests anything that isn't installed."}})
	}
	row := func(name, reason string) reportRow {
		cells := []string{"<pico-name>" + ui.Escape(name) + "</pico-name>"}
		if reason != "" && reason != "0" {
			cells = append(cells, "<pico-muted>"+escapeSuggestion(reason)+"</pico-muted>")
		}
		return reportRow{cells: cells}
	}
	if mode&suggestByPackage != 0 {
		for _, group := range groupSuggestions(suggestions, false) {
			var rows []reportRow
			for _, s := range group.entries {
				rows = append(rows, row(s.target, s.reason))
			}
			view.section(group.name+" suggests", rows)
		}
	}
	if mode&suggestBySuggestion != 0 {
		for _, group := range groupSuggestions(suggestions, true) {
			var rows []reportRow
			for _, s := range group.entries {
				rows = append(rows, row(s.source, s.reason))
			}
			view.section(group.name+" is suggested by", rows)
		}
	}
	if len(suggestions) > 0 {
		view.addSummary(count(len(groupSuggestions(suggestions, true)), "suggested package"))
	}
	if onlyDependentsOf != nil {
		if diff := len(filterSuggestions(all, installed, nil)) - len(suggestions); diff != 0 {
			view.card(ui.Card{Tone: ui.ToneNote, Title: "More suggestions", Body: []string{count(diff, "more suggestion") + " from indirect dependencies."},
				Try: []string{"<pico-name>pico suggests --all</pico-name>  <pico-muted>lists them too</pico-muted>"}})
		}
	}
}

// escapeSuggestion is escapeOutput: a reason on one line, without control characters or markup.
func escapeSuggestion(reason string) string {
	return ui.Escape(controlCharacters.ReplaceAllString(strings.ReplaceAll(reason, "\n", " "), ""))
}
