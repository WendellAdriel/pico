package cli

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// packageSelection is the answer PackageDiscoveryTrait takes after a search: a listed number, or a name
// with an optional constraint.
var packageSelection = lazyregexp.New(`^\s*(?P<name>[\S/]+)(?:\s+(?P<version>\S+))?\s*$`)

// askRequirements is determineRequirements without packages: it asks until an empty search and returns
// "name constraint" pairs, leaving existing names out of searches. A color terminal gets Pico's picker.
func (d *packageDiscovery) askRequirements(existing []string, preferredStability string) ([]string, error) {
	if d.c.IO.PicksLive() {
		return d.pickRequirements(existing, preferredStability)
	}
	io, ctx := d.c.IO, d.c.Ctx
	var requires []string
	for {
		query, err := io.Ask(ctx, ui.Question{Composer: "Search for a package: "}, "")
		if err != nil {
			return nil, err
		}
		if query == "" {
			return requires, nil
		}
		found, err := d.repos.Search(query, repository.SearchFulltext, nil)
		if err != nil {
			return nil, err
		}
		if len(found) == 0 {
			continue
		}
		matches := slices.DeleteFunc(found, func(r repository.SearchResult) bool { return slices.Contains(existing, r.Name) })
		selected := query
		if !slices.ContainsFunc(matches, func(r repository.SearchResult) bool { return r.Name == query }) {
			providers, err := d.repos.Providers(query)
			if err != nil {
				return nil, err
			}
			if len(providers) > 0 {
				matches = append([]repository.SearchResult{{Name: query}}, matches...)
			}
			io.WriteError("")
			io.WriteError(fmt.Sprintf("Found <info>%d</info> packages matching <info>%s</info>", len(matches), ui.Escape(query)))
			io.WriteError("")
			for i, match := range matches {
				io.WriteError(fmt.Sprintf(" <info>%5s</info> %s %s", "["+strconv.Itoa(i)+"]", ui.Escape(match.Name), abandonedNote(match)))
			}
			io.WriteError("")
			selected, err = io.AskValid(ctx, ui.Question{Composer: "Enter package # to add, or the complete package name if it is not listed: "}, "", 3,
				func(answer string) (string, error) { return selectPackage(answer, matches) })
			if err != nil {
				return nil, err
			}
		}
		if selected != "" && !strings.Contains(selected, " ") {
			constraint, err := io.AskValid(ctx, ui.Question{Composer: "Enter the version constraint to require (or leave blank to use the latest version): "}, "", 3,
				func(answer string) (string, error) { return strings.TrimSpace(answer), nil })
			if err != nil {
				return nil, err
			}
			if constraint == "" {
				if _, constraint, err = d.findBestVersionAndName(selected, preferredStability, false); err != nil {
					return nil, err
				}
				io.WriteError("Using version <info>" + constraint + "</info> for <info>" + ui.Escape(selected) + "</info>")
			}
			selected += " " + constraint
		}
		if selected != "" {
			requires = append(requires, selected)
			existing = append(existing, strings.Fields(selected)[0])
		}
	}
}

// selectPackage is determineRequirements' selection validator: "" for none, the name of a listed number,
// or a name with an optional constraint, which must parse.
func selectPackage(answer string, matches []repository.SearchResult) (string, error) {
	if answer == "" {
		return "", nil
	}
	// is_numeric, then isset($matches[(int) $selection]): the number is cut toward zero, so -0.5 is 0.
	if packages.IsNumeric(answer) {
		if n, _ := strconv.ParseFloat(strings.TrimSpace(answer), 64); n > -1 && n < float64(len(matches)) {
			return matches[int(n)].Name, nil
		}
	}
	m := packageSelection.FindStringSubmatch(answer)
	if m == nil {
		return "", errors.New("Not a valid selection")
	}
	if m[2] != "" {
		if _, err := version.ParseConstraints(m[2]); err != nil {
			return "", err
		}
		return m[1] + " " + m[2], nil
	}
	return m[1], nil
}

// abandonedNote is the warning a search result gets when its package is abandoned.
func abandonedNote(match repository.SearchResult) string {
	if match.Abandoned == nil || match.Abandoned == false {
		return ""
	}
	if replacement, ok := match.Abandoned.(string); ok && replacement != "" {
		return composerTagged("warning", "Abandoned. Use "+ui.Escape(replacement)+" instead.")
	}
	return composerTagged("warning", "Abandoned. No replacement was suggested.")
}

// pickRequirements is askRequirements in Pico's design: the live picker, then the constraint for each
// package picked, with the recommended one as the default.
func (d *packageDiscovery) pickRequirements(existing []string, preferredStability string) ([]string, error) {
	io, ctx := d.c.IO, d.c.Ctx
	var requires []string
	search := func(query string) (ui.PickResults, error) {
		found, err := d.repos.Search(query, repository.SearchFulltext, nil)
		if err != nil {
			return ui.PickResults{}, err
		}
		found = slices.DeleteFunc(found, func(r repository.SearchResult) bool { return slices.Contains(existing, r.Name) })
		items := make([]ui.PickItem, 0, len(found))
		for _, result := range found {
			item := ui.PickItem{Name: result.Name, Description: stringOrEmpty(result.Description)}
			switch {
			case abandonedNote(result) != "":
				item.Note, item.Warn = "abandoned", true
			case result.Raw != nil:
				if downloads, ok := result.Raw.GetString("downloads"); ok && phpjson.ToInt(downloads) > 0 {
					item.Note = shortCount(int(phpjson.ToInt(downloads))) + " ↓"
				}
			}
			items = append(items, item)
		}
		return ui.PickResults{Items: items, Total: len(items)}, nil
	}
	for {
		picked, err := io.Pick(ctx, ui.Question{Title: "Search for a package",
			Body: "Type to search. ↑↓ pick a result, enter to add it, empty enter when done."}, search)
		if err != nil {
			return nil, err
		}
		if picked == "" {
			return requires, nil
		}
		if !strings.Contains(picked, " ") {
			constraint, latest, err := d.suggestConstraint(picked, preferredStability)
			if err != nil {
				return nil, err
			}
			body := "Enter keeps the suggested constraint."
			if latest != "" {
				body = "Latest is " + ui.Escape(latest) + ". " + body
			}
			answer, err := io.AskValid(ctx, ui.Question{Composer: "Enter the version constraint to require (or leave blank to use the latest version): ",
				Title: "Version constraint for <pico-name>" + ui.Escape(picked) + "</pico-name>", Body: body}, constraint, 0,
				func(answer string) (string, error) {
					_, err := version.ParseConstraints(answer)
					return answer, err
				})
			if err != nil {
				return nil, err
			}
			picked += " " + answer
		}
		requires = append(requires, picked)
		existing = append(existing, strings.Fields(picked)[0])
	}
}

// suggestConstraint is the recommended constraint for a package and the version it comes from, or
// Composer's error when no version fits.
func (d *packageDiscovery) suggestConstraint(name, preferredStability string) (constraint, latest string, err error) {
	pkg, err := d.selector.FindBestCandidate(name, "", preferredStability, d.filter, 0, nil)
	if err != nil {
		return "", "", err
	}
	if pkg != nil {
		return d.selector.FindRecommendedRequireVersion(pkg), pkg.PrettyVersion(), nil
	}
	_, constraint, err = d.findBestVersionAndName(name, preferredStability, false)
	return constraint, "", err
}

func stringOrEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// shortCount writes a large count in three digits or fewer, such as 1.1B or 890M.
func shortCount(n int) string {
	for _, unit := range []struct {
		size   float64
		suffix string
	}{{1e9, "B"}, {1e6, "M"}, {1e3, "K"}} {
		if v := float64(n) / unit.size; v >= 1 {
			if v < 10 {
				return strconv.FormatFloat(v, 'f', 1, 64) + unit.suffix
			}
			return strconv.Itoa(int(v)) + unit.suffix
		}
	}
	return strconv.Itoa(n)
}
