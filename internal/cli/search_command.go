package cli

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/ui"
)

// composerAbandonedMark is the warning search prints before an abandoned package's description.
const composerAbandonedMark = "<warning>! Abandoned !</warning> "

// runSearch is SearchCommand::execute: the installed, platform and repository packages whose name, or
// keywords and description, match the tokens.
func runSearch(c *Context) error {
	in, io := c.Input, c.IO
	io.Wording = PicoWording
	var view *reportView
	if drawsReports(io) && in.OptionString("format") == "text" {
		tokens, _ := in.Argument("tokens").([]string)
		view = startReport(c, "search", strings.Join(tokens, " "))
	}
	// BaseCommand::initialize loads the project before the format is checked.
	p, err := c.loadProject("search", false, nil)
	if err != nil && !projectOptional(c, err) {
		return err
	}
	format := in.OptionString("format")
	if format != "text" && format != "json" {
		io.WriteError(fmt.Sprintf(`Unsupported format "%s". See help for supported formats.`, ui.Escape(format)))
		return &ExitError{Code: 1}
	}
	repos, err := searchRepositories(c, p)
	if err != nil {
		return err
	}

	mode := repository.SearchFulltext
	if in.OptionBool("only-name") {
		if in.OptionBool("only-vendor") {
			return ui.Failure("--only-name and --only-vendor cannot be used together", "Pick --only-name or --only-vendor").Err()
		}
		mode = repository.SearchName
	} else if in.OptionBool("only-vendor") {
		mode = repository.SearchVendor
	}
	var packageType *string
	if value, ok := in.Option("type").(string); ok {
		packageType = &value
	}
	tokens, _ := in.Argument("tokens").([]string)
	query := strings.Join(tokens, " ")
	if mode != repository.SearchFulltext {
		query = lazyregexp.PregQuote(query)
	}
	results, err := repos.Search(query, mode, packageType)
	if err != nil {
		return err
	}

	switch {
	case format == "json":
		list := phpjson.NewArray()
		for _, result := range results {
			list.Append(searchResultJSON(result))
		}
		encoded, err := jsonfile.Encode(list, jsonfile.DefaultIndent)
		if err != nil {
			return err
		}
		io.Write(encoded)
	case view != nil:
		drawSearchResults(view, strings.Join(tokens, " "), results)
	default:
		writeSearchResults(io, terminalWidth(c), results)
	}
	return nil
}

// searchRepositories are the installed and platform packages, then the repositories of the project or,
// outside one, of the global configuration.
func searchRepositories(c *Context, p *project.Project) (*repository.Composite, error) {
	facts, err := project.StartPlatformProbe(c.Ctx, environOf(c.Env), c.Env.Getenv)()
	if err != nil {
		return nil, err
	}
	real, err := platform.New(facts, nil)
	if err != nil {
		return nil, err
	}
	platformRepo, err := repository.NewPlatform(real)
	if err != nil {
		return nil, err
	}
	if p != nil {
		if err := c.commandEvent(p); err != nil {
			return nil, err
		}
		installed := repository.NewComposite(p.Local, platformRepo)
		return repository.NewComposite(append([]repository.Repository{installed}, p.Repos.Repositories()...)...), nil
	}

	config, named, err := defaultRepos(c, "search")
	if err != nil {
		return nil, err
	}
	vendor, err := config.Get("vendor-dir", 0)
	if err != nil {
		return nil, err
	}
	local := repository.NewInstalledFilesystem(filepath.Join(phpjson.ToString(vendor), "composer", "installed.json"))
	repos := []repository.Repository{repository.NewComposite(local, platformRepo)}
	for _, repo := range named {
		repos = append(repos, repo.Repo)
	}
	return repository.NewComposite(repos...), nil
}

// searchResultJSON is a result as the repository returned it: a search API's whole entry, or the name,
// description and abandoned flag a package list gives.
func searchResultJSON(result repository.SearchResult) *phpjson.Array {
	if result.Raw != nil {
		return result.Raw
	}
	entry := phpjson.NewArray()
	entry.SetString("name", result.Name)
	if result.Description != nil {
		entry.SetString("description", *result.Description)
	} else {
		entry.SetString("description", nil)
	}
	if result.Abandoned != nil {
		entry.SetString("abandoned", result.Abandoned)
	}
	return entry
}

// searchURL is the result's url field, which a search API gives.
func searchURL(result repository.SearchResult) (string, bool) {
	if result.Raw == nil {
		return "", false
	}
	url, ok := result.Raw.GetString("url")
	if !ok || url == nil {
		return "", false
	}
	return phpjson.ToString(url), true
}

// writeSearchResults prints one line per result: the name padded to the longest, then the description
// cut to fit the terminal.
func writeSearchResults(io *ui.IO, width int, results []repository.SearchResult) {
	nameLength := 0
	for _, result := range results {
		nameLength = max(nameLength, len(result.Name))
	}
	nameLength++
	for _, result := range results {
		warning := ""
		if phpjson.Truthy(result.Abandoned) {
			warning = composerAbandonedMark
		}
		description := truncateDescription(result, width-nameLength-len(warning)-2)
		padding := strings.Repeat(" ", nameLength-len(result.Name))
		if url, ok := searchURL(result); ok {
			io.Write("<href=" + ui.Escape(url) + ">" + result.Name + "</>" + padding + warning + description)
		} else {
			io.Write(result.Name + padding + warning + description)
		}
	}
}

// truncateDescription is the description cut to remaining bytes with "...", then escaped.
func truncateDescription(result repository.SearchResult, remaining int) string {
	description := ""
	if result.Description != nil {
		description = *result.Description
	}
	if len(description) > remaining {
		description = description[:max(0, remaining-3)] + "..."
	}
	return ui.Escape(description)
}

// drawSearchResults is the text format in Pico's design: the matching packages in a panel, each once, an
// abandoned one marked, then the count.
func drawSearchResults(view *reportView, query string, results []repository.SearchResult) {
	defer view.flush()
	var rows []reportRow
	seen := map[string]bool{}
	for _, result := range results {
		if seen[result.Name] {
			continue
		}
		seen[result.Name] = true
		name := "<pico-name>" + ui.Escape(result.Name) + "</pico-name>"
		if url, ok := searchURL(result); ok {
			name = "<href=" + ui.Escape(url) + ">" + name + "</>"
		}
		mark := ""
		if phpjson.Truthy(result.Abandoned) {
			mark = "<pico-warning>abandoned</pico-warning>"
		}
		description := ""
		if result.Description != nil {
			description = "<pico-muted>" + ui.Escape(strtok(*result.Description)) + "</pico-muted>"
		}
		rows = append(rows, reportRow{cells: []string{name, mark, description}})
	}
	if len(rows) == 0 {
		view.card(ui.Card{Tone: ui.ToneNote, Title: "No package matches " + ui.Escape(query), Body: []string{"A shorter or different term may find one."}})
		return
	}
	view.section("Results", rows)
	verb := " match "
	if len(rows) == 1 {
		verb = " matches "
	}
	view.addSummary(count(len(rows), "package") + verb + ui.Escape(query))
}
