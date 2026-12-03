package cli

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// repositoryEntry is one repository as repo list shows it; disabled ones have no type or URL.
type repositoryEntry struct {
	name, kind, url string
	disabled        bool
}

// runRepository is RepositoryCommand::execute: it lists and edits the repositories of composer.json or
// the global config.json. Piped, only list and get-url print, as in Composer.
func runRepository(c *Context) error {
	cmd := &configCommand{c: c}
	if _, err := c.tryProject(); err != nil {
		return err
	}
	if err := cmd.initializeConfigFile(); err != nil {
		return err
	}
	in := c.Input
	action := strings.ToLower(phpjson.ToString(in.Argument("action")))
	name, hasName := in.Argument("name").(string)
	arg1, hasArg1 := in.Argument("arg1").(string)
	data, err := cmd.configFile.Read()
	if err != nil {
		return err
	}
	if err := cmd.config.Merge(data, cmd.configFile.Path); err != nil {
		return err
	}
	repo := &repositoryCommand{configCommand: cmd, name: name}

	switch action {
	case "list", "ls", "show":
		repo.list()
		return nil
	case "add":
		if !hasName {
			return consoleErrorf("You must pass a repository name. Example: composer repo add foo vcs https://example.org").
				titled("Name the repository", "For example: <pico-name>pico repo add foo vcs https://example.org</pico-name>")
		}
		if !hasArg1 {
			return consoleErrorf("You must pass the type and a url, or a JSON string.").
				titled("Pass the repository", "Give its type and URL, or the repository as JSON.")
		}
		return repo.add(arg1)
	case "remove", "rm", "delete":
		if !hasName {
			return consoleErrorf("You must pass the repository name to remove.").titled("Name the repository to remove")
		}
		if err := cmd.configSource.RemoveRepository(name); err != nil {
			return err
		}
		if isPackagist(name) {
			if err := cmd.configSource.AddRepository("packagist.org", false, true); err != nil {
				return err
			}
			return repo.changed("", "", "Disabled packagist.org", "Pico no longer looks packages up on packagist.org.")
		}
		return repo.changed("", "", "Removed repository "+name, "")
	case "set-url", "seturl":
		if !hasName || !hasArg1 {
			return consoleErrorf("Usage: composer repo set-url <name> <new-url>").
				titled("Name the repository and its new URL", "For example: <pico-name>pico repo set-url foo https://git.example.org/acme/foo</pico-name>")
		}
		if err := cmd.configSource.SetRepositoryURL(name, arg1); err != nil {
			return err
		}
		return repo.changed(name, badge("pico-warning", "~"), "Changed the URL of "+name, "")
	case "get-url", "geturl":
		if !hasName {
			return consoleErrorf("Usage: composer repo get-url <name>").titled("Name the repository", "For example: <pico-name>pico repo get-url foo</pico-name>")
		}
		return repo.getURL()
	case "disable":
		if !hasName {
			return consoleErrorf("Usage: composer repo disable packagist.org").titled("Name the repository", "Only <pico-name>packagist.org</pico-name> can be disabled.")
		}
		if !isPackagist(name) {
			return consoleErrorf("Only packagist.org can be enabled/disabled using this command. Use add/remove for other repositories.").
				titled("Only packagist.org can be disabled", "Use <pico-name>pico repo remove "+ui.Escape(name)+"</pico-name> for other repositories.")
		}
		if err := cmd.configSource.AddRepository("packagist.org", false, in.OptionBool("append")); err != nil {
			return err
		}
		return repo.changed("", "", "Disabled packagist.org", "Pico no longer looks packages up on packagist.org.")
	case "enable":
		if !hasName {
			return consoleErrorf("Usage: composer repo enable packagist.org").titled("Name the repository", "Only <pico-name>packagist.org</pico-name> can be enabled.")
		}
		if !isPackagist(name) {
			return consoleErrorf("Only packagist.org can be enabled/disabled using this command.").titled("Only packagist.org can be enabled")
		}
		if err := cmd.configSource.RemoveRepository("packagist.org"); err != nil {
			return err
		}
		return repo.changed("", "", "Enabled packagist.org", "")
	}
	return consoleErrorf(`Unknown action "%s". Use list, add, remove, set-url, get-url, enable, disable`, action).
		titled("Unknown repository action", "Use list, add, remove, set-url, get-url, enable or disable.")
}

type repositoryCommand struct {
	*configCommand
	name string
}

func repositoryCount(n int) string {
	if n == 1 {
		return "1 repository"
	}
	return strconv.Itoa(n) + " repositories"
}

func isPackagist(name string) bool {
	return name == "packagist" || name == "packagist.org"
}

// list is listRepositories: the merged repositories, with packagist.org shown as disabled when no
// composer repository on a packagist.org host is left.
func (r *repositoryCommand) list() {
	repos := r.config.Repositories().Clone()
	packagist := false
	for _, repo := range repos.Values() {
		kind, _ := phpjson.Path(repo, "type").(string)
		address, _ := phpjson.Path(repo, "url").(string)
		if parsed, err := url.Parse(address); kind == "composer" && err == nil && strings.HasSuffix(parsed.Hostname(), "packagist.org") {
			packagist = true
			break
		}
	}
	if !packagist {
		disabled := phpjson.NewArray()
		disabled.SetString("packagist.org", false)
		repos.Append(disabled)
	}
	entries := repositoryEntries(repos)
	if !drawsReports(r.c.IO) {
		if len(entries) == 0 {
			r.c.IO.Write("No repositories configured")
		}
		for _, e := range entries {
			if e.disabled {
				r.c.IO.Write("[" + e.name + "] <info>disabled</info>")
				continue
			}
			r.c.IO.Write("[" + e.name + "] <info>" + e.kind + "</info> " + e.url)
		}
		return
	}
	enabled := 0
	var disabled []string
	for _, e := range entries {
		if e.disabled {
			disabled = append(disabled, e.name+" disabled")
			continue
		}
		enabled++
	}
	view := startReport(r.c, "repository", r.shownFile()+" · "+repositoryCount(enabled))
	view.section("Repositories", repositoryRows(entries, "", ""))
	view.addSummary(repositoryCount(enabled))
	view.addSummary(disabled...)
	try := []string{"pico repo add <name> vcs <url>"}
	if !packagist {
		try = append(try, "pico repo enable packagist.org")
	}
	view.card(ui.Card{Tone: ui.ToneNote, Title: "Add a repository", Try: try})
	view.flush()
}

// add is the add action: the repository as JSON, or a type and a URL, placed by --before, --after or
// --append.
func (r *repositoryCommand) add(arg1 string) error {
	in := r.c.Input
	var config any
	if jsonObjectStart.MatchString(arg1) {
		parsed, err := jsonfile.ParseJSON(arg1, "")
		if err != nil {
			return err
		}
		config = parsed
	} else {
		arg2, hasArg2 := in.Argument("arg2").(string)
		if !hasArg2 {
			return consoleErrorf("You must pass the type and a url. Example: composer repo add foo vcs https://example.org").
				titled("Pass the repository URL", "For example: <pico-name>pico repo add foo vcs https://example.org</pico-name>")
		}
		repo := phpjson.NewArray()
		repo.SetString("type", arg1)
		repo.SetString("url", arg2)
		config = repo
	}
	before, hasBefore := in.Option("before").(string)
	after, hasAfter := in.Option("after").(string)
	if hasBefore && hasAfter {
		return consoleErrorf("You can not combine --before and --after").titled("--before and --after conflict", "Pass one of them.")
	}
	title := "Added repository " + r.name
	switch {
	case hasBefore || hasAfter:
		reference, offset := before, 0
		title += " before " + before
		if hasAfter {
			reference, offset = after, 1
			title = "Added repository " + r.name + " after " + after
		}
		if err := r.configSource.InsertRepository(r.name, config, reference, offset); err != nil {
			return err
		}
	default:
		if err := r.configSource.AddRepository(r.name, config, in.OptionBool("append")); err != nil {
			return err
		}
	}
	return r.changed(r.name, badge("pico-success", "+"), title, "Repositories are searched top to bottom.")
}

// getURL prints the named repository's URL, the same on a terminal, so scripts can read it.
func (r *repositoryCommand) getURL() error {
	repos := r.config.Repositories()
	found, ok := repos.GetString(r.name)
	if _, isArray := found.(*phpjson.Array); !ok || !isArray {
		found = nil
		for _, repo := range repos.Values() {
			if repoName, named := phpjson.Path(repo, "name").(string); named && repoName == r.name {
				found = repo
				break
			}
		}
	}
	if found == nil {
		return consoleErrorf("There is no %s repository defined", r.name).
			titled("No repository named "+ui.Escape(r.name), "<pico-name>pico repo list</pico-name> shows the repositories.")
	}
	address, isString := phpjson.Path(found, "url").(string)
	if !isString {
		return consoleErrorf("The %s repository does not have a URL", r.name).titled(ui.Escape(r.name) + " has no URL")
	}
	r.c.IO.Write(ui.Escape(address))
	return nil
}

// changed draws the file's repositories after an edit, with mark beside the one named marked, and a
// success card. Piped, it prints nothing, as Composer does.
func (r *repositoryCommand) changed(marked, mark, title, body string) error {
	if !drawsReports(r.c.IO) {
		return nil
	}
	data, err := r.configFile.Read()
	if err != nil {
		return err
	}
	repos, _ := phpjson.Path(data, "repositories").(*phpjson.Array)
	if repos == nil {
		repos = phpjson.NewArray()
	}
	view := startReport(r.c, "repository", phpjson.ToString(r.c.Input.Argument("action"))+" · "+r.shownFile())
	if entries := repositoryEntries(repos); len(entries) > 0 {
		view.section("Repositories", repositoryRows(entries, marked, mark))
	}
	card := ui.Card{Tone: ui.ToneSuccess, Title: ui.Escape(title), Try: []string{"pico update"}}
	if body != "" {
		card.Body = []string{body}
	}
	view.card(card)
	view.flush()
	return nil
}

// repositoryEntries reads repositories as listRepositories does: a false value or a one-key false map is
// a disabled repository, others take their name from "name" or their key.
func repositoryEntries(repos *phpjson.Array) []repositoryEntry {
	var entries []repositoryEntry
	for i, key := range repos.Keys() {
		value := repos.Values()[i]
		if value == false {
			entries = append(entries, repositoryEntry{name: key.String(), disabled: true})
			continue
		}
		repo, ok := value.(*phpjson.Array)
		if !ok {
			continue
		}
		if repo.Len() == 1 && repo.Values()[0] == false {
			entries = append(entries, repositoryEntry{name: repo.Keys()[0].String(), disabled: true})
			continue
		}
		entry := repositoryEntry{name: key.String(), kind: "unknown"}
		if name, ok := repo.GetString("name"); ok && name != nil {
			entry.name = phpjson.ToString(name)
		}
		if kind, ok := repo.GetString("type"); ok && kind != nil {
			entry.kind = phpjson.ToString(kind)
		}
		if address, ok := repo.GetString("url"); ok && address != nil {
			entry.url = phpjson.ToString(address)
		} else {
			entry.url = jsonfile.EncodeValue(repo)
		}
		entries = append(entries, entry)
	}
	return entries
}

// repositoryRows are the panel rows; with a mark, the repository named marked gets it and the rest a gap.
func repositoryRows(entries []repositoryEntry, marked, mark string) []reportRow {
	rows := make([]reportRow, 0, len(entries))
	for _, e := range entries {
		var cells []string
		switch {
		case mark != "" && e.name == marked:
			cells = append(cells, mark)
		case mark != "":
			cells = append(cells, " ")
		}
		cells = append(cells, "<pico-name>"+ui.Escape(e.name)+"</pico-name>")
		if e.disabled {
			cells = append(cells, badge("pico-warning", "disabled"))
		} else {
			cells = append(cells, ui.Escape(e.kind), "<pico-muted>"+ui.Escape(e.url)+"</pico-muted>")
		}
		rows = append(rows, reportRow{cells: cells})
	}
	return rows
}
