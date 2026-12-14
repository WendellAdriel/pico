package cli

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/ui"
)

// updateCandidate is an installed package with a newer version, or a requirement of a project with
// nothing installed, where from and to are empty.
type updateCandidate struct {
	name, from, to       string
	fromNormal, toNormal string
}

// selectUpdates is UpdateCommand::getPackagesInteractively: it asks which of the packages with newer
// versions to update, limited to names when there are any. A color terminal gets Pico's checkboxes.
func selectUpdates(c *Context, p *project.Project, names []string) ([]string, error) {
	io := c.IO
	if !io.Interactive {
		return nil, consoleErrorf("--interactive cannot be used in non-interactive terminals.").
			titled("--interactive needs a terminal", "Pass the packages to update instead.")
	}
	live := io.PicksLive()
	if live {
		io.WriteHeader(ui.Header("pico", "update", viewDetail(c, "update")))
	} else {
		io.WriteError("<info>Loading packages that can be updated...</info>")
	}
	candidates, err := updateCandidates(c, p, names)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, ui.Failure("Could not find any package with new versions available", "Everything is up to date",
			"No installed package has a newer version its constraint allows.").Err()
	}
	if live {
		return pickUpdates(c, candidates)
	}

	width := 0
	for _, candidate := range candidates {
		width = max(width, len(candidate.name))
	}
	lead := []string{"Select packages: (Select more than one value separated by comma) "}
	for _, candidate := range candidates {
		value := ""
		if candidate.from != "" {
			value = "<comment>" + candidate.from + "</comment> => <comment>" + candidate.to + "</comment>"
		}
		lead = append(lead, fmt.Sprintf("  [<info>%-*s</info>] %s", width, candidate.name, value))
	}
	answer, err := io.Ask(c.Ctx, ui.Question{Lead: strings.Join(lead, "\n"), Composer: " > "}, "")
	if err != nil {
		return nil, err
	}
	selected, err := chooseUpdates(candidates, answer)
	if err != nil {
		return nil, err
	}

	table := ui.SymfonyTable{Headers: []string{"Selected packages"}}
	for _, name := range selected {
		table.Rows = append(table.Rows, []string{ui.Escape(ui.Sanitize(name))})
	}
	for _, line := range table.Render() {
		io.Write(line)
	}
	plural := "s"
	if len(selected) == 1 {
		plural = ""
	}
	ok, err := io.Confirm(c.Ctx, ui.Question{Composer: "Would you like to continue and update the above package" + plural + " [<comment>yes</comment>]? "}, true)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ui.Failure("Installation aborted.", "Update canceled", "Nothing changed.").Err()
	}
	return selected, nil
}

// updateCandidates lists the locked, or else installed, packages with a newer version their root
// constraint and stability allow, as createVersionSelector's selector finds it.
func updateCandidates(c *Context, p *project.Project, names []string) ([]updateCandidate, error) {
	var installed []packages.Interface
	var err error
	if p.IsLocked() {
		var locked *repository.Lock
		if locked, err = p.LockedRepository(true); err == nil {
			installed, err = locked.Packages()
		}
	} else {
		installed, err = p.Local.Packages()
	}
	if err != nil {
		return nil, err
	}
	set := resolve.NewRepositorySet("stable", nil, nil, nil, nil, nil)
	if err := set.AddRepository(repository.NewComposite(p.Repos.Repositories()...)); err != nil {
		return nil, err
	}
	selector, err := resolve.NewVersionSelector(set, nil)
	if err != nil {
		return nil, err
	}
	root := p.Root.Data()
	requires := map[string]*packages.Link{}
	var order []string
	for _, linkType := range []string{packages.Require, packages.DevRequire} {
		for _, link := range p.Root.Links(linkType) {
			if _, seen := requires[link.Target]; !seen {
				order = append(order, link.Target)
			}
			requires[link.Target] = link
		}
	}
	filter := packages.NamesToRegexp(names)

	var candidates []updateCandidate
	for _, pkg := range installed {
		name := pkg.Name()
		if len(names) > 0 && !filter.MatchString(name) {
			continue
		}
		constraint := ""
		if link, ok := requires[name]; ok {
			constraint = link.PrettyConstraint
		}
		stability := root.MinimumStability
		if root.StabilityFlags != nil {
			if flag, ok := root.StabilityFlags.GetString(name); ok {
				stability = stabilityName(flag)
			}
		}
		latest, err := selector.FindBestCandidate(name, constraint, stability, platformFilter(c.Input), 0, nil)
		if err != nil {
			return nil, err
		}
		if latest == nil || (pkg.Version() == latest.Version() && !latest.IsDev()) {
			continue
		}
		candidate := updateCandidate{name: name, from: pkg.PrettyVersion(), to: latest.PrettyVersion(), fromNormal: pkg.Version(), toNormal: latest.Version()}
		// A package listed twice, such as an alias, keeps its first place with the last versions found.
		if i := slices.IndexFunc(candidates, func(c updateCandidate) bool { return c.name == name }); i >= 0 {
			candidates[i] = candidate
		} else {
			candidates = append(candidates, candidate)
		}
	}
	if len(installed) == 0 {
		for _, name := range order {
			if !packages.IsPlatformPackage(name) {
				candidates = append(candidates, updateCandidate{name: name})
			}
		}
	}
	return candidates, nil
}

// chooseUpdates is ChoiceQuestion's multiselect validator for named choices: names separated by commas,
// in the order given.
func chooseUpdates(candidates []updateCandidate, answer string) ([]string, error) {
	notInstalled := func(value string) error {
		return ui.Failure(fmt.Sprintf(`No package named "%s" is installed.`, value), "No update for "+ui.Escape(value),
			"Type the names in brackets, separated by commas.").Err()
	}
	answer = strings.TrimSpace(answer)
	if answer == "" || strings.HasPrefix(answer, ",") || strings.HasSuffix(answer, ",") || strings.Contains(answer, ",,") {
		return nil, notInstalled(answer)
	}
	var selected []string
	for value := range strings.SplitSeq(answer, ",") {
		value = strings.TrimSpace(value)
		if !slices.ContainsFunc(candidates, func(c updateCandidate) bool { return c.name == value }) {
			return nil, notInstalled(value)
		}
		selected = append(selected, value)
	}
	return selected, nil
}

// pickUpdates asks with checkboxes, which start checked for the updates a caret constraint on the
// installed version allows.
func pickUpdates(c *Context, candidates []updateCandidate) ([]string, error) {
	arrow := "→"
	if c.IO.ASCII {
		arrow = "->"
	}
	fromWidth, toWidth := 0, 0
	for _, candidate := range candidates {
		fromWidth, toWidth = max(fromWidth, len(candidate.from)), max(toWidth, len(candidate.to))
	}
	var choices []ui.Choice
	var checked []string
	for _, candidate := range candidates {
		choice := ui.Choice{Key: candidate.name, Label: "<pico-name>" + ui.Escape(candidate.name) + "</pico-name>"}
		kind, compatible := updateKind(candidate.fromNormal, candidate.toNormal)
		if candidate.from != "" {
			choice.Note = fmt.Sprintf("%-*s %s %-*s", fromWidth, ui.Escape(candidate.from), arrow, toWidth, ui.Escape(candidate.to))
			switch kind {
			case "major":
				choice.Note += "  <pico-warning>major</pico-warning>"
			case "":
				choice.Note = strings.TrimRight(choice.Note, " ")
			default:
				choice.Note += "  <pico-muted>" + kind + "</pico-muted>"
			}
		}
		if compatible || candidate.from == "" {
			checked = append(checked, candidate.name)
		}
		choices = append(choices, choice)
	}
	return c.IO.PickMany(c.Ctx, ui.Question{
		Title:   "Which packages should be updated?",
		Body:    "Packages with newer versions. space toggles, enter updates the selected ones.",
		Choices: choices,
	}, checked, "update")
}

// updateKind names the part of a normalized version an update changes: major, minor or patch, or "" when
// either is not a numbered release. compatible reports whether ^from allows to, which is no 0.x minor bump.
func updateKind(from, to string) (kind string, compatible bool) {
	a, b := versionParts(from), versionParts(to)
	if a == nil || b == nil {
		return "", false
	}
	switch {
	case a[0] != b[0]:
		return "major", false
	case a[1] != b[1]:
		return "minor", a[0] != 0
	}
	return "patch", true
}

// versionParts is the major, minor and patch numbers of a normalized version such as 1.2.0.0, or nil.
func versionParts(normalized string) []int {
	fields := strings.SplitN(normalized, ".", 4)
	if len(fields) < 3 {
		return nil
	}
	parts := make([]int, 3)
	for i := range parts {
		n, err := strconv.Atoi(fields[i])
		if err != nil {
			return nil
		}
		parts[i] = n
	}
	return parts
}
