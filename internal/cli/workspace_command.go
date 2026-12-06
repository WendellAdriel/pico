package cli

import (
	"encoding/json"
	"errors"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/workspace"
)

// workspaceMemberCommands are the commands pico workspace runs in each member (decision 2).
var workspaceMemberCommands = []string{"install", "update", "audit", "dump-autoload", "dumpautoload", "validate", "run-script", "run"}

var workspaceCommand = Command{Name: "workspace", Aliases: []string{"ws"}, Description: "Lists the projects of a workspace and runs commands in them",
	Help: "The <info>workspace</info> command works on the projects that pico.config.yaml's <comment>workspace</comment> list names. " +
		"Its own options go before the command; everything after the command goes to each project:\n\n" +
		"  <info>%command.full_name% list</info>                         lists the projects and their local dependencies\n" +
		"  <info>%command.full_name% validate</info>                     checks the workspace\n" +
		"  <info>%command.full_name% --filter acme/api... --plan install --no-dev</info>\n\n" +
		"Filters: <comment>acme/api</comment> or <comment>acme/*</comment> by name, <comment>./apps/*</comment> by path, " +
		"<comment>acme/api...</comment> with what it depends on, <comment>...acme/lib</comment> with what depends on it, <comment>!acme/legacy</comment> to leave out.",
	Definition: Definition{
		Arguments: []Argument{
			{Name: "args", Array: true, Description: "list, or a command to run in each project (install, update, audit, dump-autoload, validate, run-script) and its arguments", Default: []string{}},
		},
		Options: []Option{
			{Name: "filter", AcceptValue: true, ValueRequired: true, Array: true, Description: "Projects to work on, by name, ./path, name... (with its dependencies) or ...name (with its dependents); !filter leaves out", Default: []string{}},
			{Name: "jobs", AcceptValue: true, ValueRequired: true, Description: "How many projects run at once", Default: "4"},
			{Name: "plan", Description: "Prints which projects would run, in order, with each command, and runs nothing", Default: false},
			{Name: "format", Shortcut: "f", AcceptValue: true, ValueRequired: true, Description: "list: text or json", Default: "text"},
		},
	},
	Run: runWorkspace, ignoreValidation: true}

// workspaceRun is one pico workspace run: the workspace options and the command line for the members.
type workspaceRun struct {
	c       *Context
	typed   string
	filters []workspace.Filter
	jobs    int
	plan    bool
	json    bool
	command []string
}

func runWorkspace(c *Context) error {
	c.IO.Wording = PicoWording
	r, err := parseWorkspaceArgs(c)
	if err != nil {
		return err
	}
	ws, err := workspace.Find(getwd(c.Env))
	if errors.Is(err, workspace.ErrNoWorkspace) {
		ui.Report(c.IO, ui.Normal, ui.Failure("<error>No workspace here: no pico.config.yaml above this folder lists workspace members.</error>",
			"No workspace here", "No pico.config.yaml above this folder lists workspace members.").
			WithTry("<pico-muted>add</pico-muted> <pico-name>workspace: [apps/*, packages/*]</pico-name> <pico-muted>to pico.config.yaml</pico-muted>"))
		return &ExitError{Code: 1}
	}
	if err != nil {
		ui.Report(c.IO, ui.Normal, ui.Failure("<error>"+ui.Escape(err.Error())+"</error>", "Can't read the workspace settings", ui.Escape(err.Error())))
		return &ExitError{Code: 1}
	}
	if len(r.command) == 0 {
		return consoleErrorf("Not enough arguments: name list, validate or a command to run in each project.").
			titled("Name what to do", "Use <pico-name>list</pico-name>, <pico-name>validate</pico-name> or one of: "+memberCommandList()+".")
	}
	name := strings.ToLower(r.command[0])
	switch {
	case name == "list" && !r.plan:
		return r.list(ws)
	case name == "validate" && !r.plan && len(r.command) > 1:
		// Member validate runs, which would take these arguments, come with running commands in members.
		return consoleErrorf("validate takes no arguments yet, but got %q.", r.command[1]).titled("validate takes no arguments yet")
	case name == "validate" && !r.plan:
		return r.validate(ws)
	case !slices.Contains(workspaceMemberCommands, name):
		return consoleErrorf("pico workspace cannot run %q. It runs: %s.", r.command[0], strings.Join(workspaceMemberCommands, ", ")).
			titled("pico workspace can't run "+ui.Escape(r.command[0]), "It runs "+memberCommandList()+".")
	case r.json:
		return consoleErrorf("--format json works with list.").titled("--format json works with list")
	}
	selected, err := r.selection(ws)
	if err != nil {
		return err
	}
	if !r.plan {
		ui.Report(c.IO, ui.Normal, ui.Failure("<error>Running commands across members is not available yet. Use --plan to see the plan.</error>",
			"Only --plan works for now", "Running commands across members is not available yet. This Pico can list the members and plan the run.").
			WithTry("<pico-name>pico "+r.typed+" --plan "+ui.Escape(strings.Join(r.command, " "))+"</pico-name> <pico-muted>shows what it would run</pico-muted>"))
		return &ExitError{Code: 1}
	}
	return r.showPlan(ws, selected)
}

// shellLine is a member command line as it would be typed: words a shell would split or expand quoted,
// the rest, such as package names and options, as they are.
func shellLine(words []string) string {
	quoted := make([]string, len(words))
	for i, word := range words {
		switch match := optionValue.FindStringSubmatch(word); {
		case match != nil:
			quoted[i] = match[1] + shellWord(match[2])
		default:
			quoted[i] = shellWord(word)
		}
	}
	return strings.Join(quoted, " ")
}

func memberCommandList() string {
	return "<pico-name>install</pico-name>, <pico-name>update</pico-name>, <pico-name>audit</pico-name>, <pico-name>dump-autoload</pico-name>, " +
		"<pico-name>validate</pico-name> <pico-muted>and</pico-muted> <pico-name>run-script</pico-name>"
}

// parseWorkspaceArgs splits the command line at the member command: options before it are the
// workspace's own, and everything from it on goes to each member unchanged. Application options such
// as --no-ansi may also stand before it; the application has already applied them.
func parseWorkspaceArgs(c *Context) (*workspaceRun, error) {
	r := &workspaceRun{c: c, typed: "workspace", jobs: min(4, runtime.NumCPU())}
	tokens := c.Input.tokens
	start := 0
	for start < len(tokens) && strings.HasPrefix(tokens[start], "-") {
		skip := globalValueTokens(c, tokens[start])
		if skip < 0 {
			return nil, consoleErrorf("The \"%s\" option does not exist.", tokens[start]).titled("Unknown option " + ui.Escape(tokens[start]))
		}
		start += 1 + skip
	}
	if start < len(tokens) {
		// The header names the alias when it was typed, and the command for any abbreviation.
		if strings.EqualFold(tokens[start], "ws") {
			r.typed = "ws"
		}
		start++
	}
	format := "text"
	for i := start; i < len(tokens); i++ {
		token := tokens[i]
		if !strings.HasPrefix(token, "-") || token == "-" {
			// list runs no member command, so its options may follow it too.
			if strings.EqualFold(token, "list") && r.command == nil {
				r.command = []string{"list"}
				continue
			}
			if r.command != nil {
				return nil, consoleErrorf("list takes no arguments, but got %q.", token).titled("list takes no arguments")
			}
			r.command = tokens[i:]
			break
		}
		if token == "--" {
			r.command = tokens[i+1:]
			break
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(token, "-"), "=")
		if !strings.HasPrefix(token, "--") && len(name) > 1 {
			name, value, hasValue = name[:1], name[1:], true
		}
		switch name {
		case "filter", "jobs", "format", "f":
			if !hasValue {
				if i+1 == len(tokens) {
					return nil, consoleErrorf("The \"--%s\" option requires a value.", name).titled("--" + name + " needs a value")
				}
				i++
				value = tokens[i]
			}
		case "plan":
			r.plan = true
			continue
		default:
			if skip := globalValueTokens(c, token); skip >= 0 {
				i += skip
				continue
			}
			return nil, consoleErrorf("The \"%s\" option does not exist before the workspace command.", token).
				titled("Unknown option "+ui.Escape(token), "Put the options of the command to run after its name, such as <pico-name>pico ws install --no-dev</pico-name>.")
		}
		switch name {
		case "filter":
			f, err := workspace.ParseFilter(value)
			if err != nil {
				return nil, consoleErrorf("Invalid filter: %s.", err).titled("Invalid filter " + ui.Escape(value))
			}
			r.filters = append(r.filters, f)
		case "jobs":
			jobs, err := strconv.Atoi(value)
			if err != nil || jobs < 1 {
				return nil, consoleErrorf("--jobs takes a positive number, not %q.", value).titled("--jobs takes a positive number")
			}
			r.jobs = jobs
		default:
			format = value
		}
	}
	switch format {
	case "text":
	case "json":
		r.json = true
	default:
		return nil, consoleErrorf("Unsupported format %q. Use text or json.", format).titled("Unsupported format "+ui.Escape(format), "Use text or json.")
	}
	return r, nil
}

// globalValueTokens reports how many following tokens an application option takes as its value, or -1
// when token is no application option.
func globalValueTokens(c *Context, token string) int {
	name, _, hasValue := strings.Cut(token, "=")
	var option Option
	var ok bool
	if long, isLong := strings.CutPrefix(name, "--"); isLong {
		option, ok = c.App.global.option(long)
		if !ok {
			// --no-ansi negates --ansi.
			option, ok = c.App.global.negated(long)
		}
	} else {
		option, ok = c.App.global.optionForShortcut(strings.TrimLeft(name, "-")[:1])
		hasValue = hasValue || len(strings.TrimLeft(name, "-")) > 1
	}
	if !ok {
		return -1
	}
	if option.ValueRequired && !hasValue {
		return 1
	}
	return 0
}

// selection applies the filters, and stops on the workspace's errors.
func (r *workspaceRun) selection(ws *workspace.Workspace) ([]*workspace.Member, error) {
	if errs := ws.Errors(); len(errs) > 0 {
		return nil, r.reportErrors(errs)
	}
	selected, err := ws.Select(r.filters, getwd(r.c.Env))
	if err != nil {
		text := err.Error()
		return nil, consoleErrorf("%s.", strings.ToUpper(text[:1])+text[1:]).titled(ui.Escape(strings.ToUpper(text[:1]) + text[1:]))
	}
	return ws.Order(selected), nil
}

func (r *workspaceRun) reportErrors(errs []workspace.Problem) error {
	for _, p := range errs {
		ui.Report(r.c.IO, ui.Normal, ui.Failure("<error>"+ui.Escape(p.Message)+"</error>", ui.Escape(p.Title), ui.Escape(p.Message)))
	}
	return &ExitError{Code: 1}
}

func (r *workspaceRun) where(ws *workspace.Workspace, members int) string {
	return tildePath(r.c.Env, ws.Root) + " · " + count(members, "member")
}

func (r *workspaceRun) list(ws *workspace.Workspace) error {
	if r.json {
		type member struct {
			Name         string   `json:"name"`
			Path         string   `json:"path"`
			Dependencies []string `json:"dependencies"`
		}
		out := struct {
			Root    string   `json:"root"`
			Members []member `json:"members"`
		}{Root: ws.Root, Members: []member{}}
		for _, m := range ws.Members {
			out.Members = append(out.Members, member{m.Name, m.Path, append([]string{}, m.Dependencies...)})
		}
		data, err := json.MarshalIndent(out, "", "    ")
		if err != nil {
			return err
		}
		r.c.IO.WriteRaw(string(data) + "\n")
		return r.listErrors(ws)
	}
	if !drawsReports(r.c.IO) {
		for _, m := range ws.Members {
			r.c.IO.Write(ui.Escape(strings.TrimSpace(m.Name + " " + m.Path + " " + strings.Join(m.Dependencies, ","))))
		}
		return r.listErrors(ws)
	}
	view := startReport(r.c, r.typed+" list", r.where(ws, len(ws.Members)))
	var rows []reportRow
	edges := 0
	for _, m := range ws.Members {
		uses := ""
		if len(m.Dependencies) > 0 {
			uses = "<pico-muted>uses " + ui.Escape(strings.Join(m.Dependencies, ", ")) + "</pico-muted>"
		}
		edges += len(m.Dependencies)
		rows = append(rows, reportRow{cells: []string{"<pico-name>" + ui.Escape(m.Name) + "</pico-name>", ui.Escape(m.Path), uses}})
	}
	view.section("Members · "+strconv.Itoa(len(rows)), rows)
	noun := "local dependencies"
	if edges == 1 {
		noun = "local dependency"
	}
	view.addSummary("<pico-success>"+count(len(rows), "member")+"</pico-success>", strconv.Itoa(edges)+" "+noun)
	for _, p := range ws.Errors() {
		view.card(ui.Card{Tone: ui.ToneError, Title: ui.Escape(p.Title), Body: []string{ui.Escape(p.Message)}})
	}
	view.flush()
	if len(ws.Errors()) > 0 {
		return &ExitError{Code: 1}
	}
	return nil
}

// listErrors reports the workspace's errors after a plain or JSON list.
func (r *workspaceRun) listErrors(ws *workspace.Workspace) error {
	if errs := ws.Errors(); len(errs) > 0 {
		return r.reportErrors(errs)
	}
	return nil
}

func (r *workspaceRun) validate(ws *workspace.Workspace) error {
	problems := ws.Check(r.c.Ctx, environOf(r.c.Env))
	errs := 0
	for _, p := range problems {
		if p.Error {
			errs++
		}
	}
	warnings := len(problems) - errs
	if !drawsReports(r.c.IO) {
		for _, p := range problems {
			kind := "Warning: "
			if p.Error {
				kind = "Error: "
			}
			r.c.IO.Write(ui.Escape(kind + p.Message))
		}
		r.c.IO.Write(ui.Escape(count(len(ws.Members), "member") + ", " + count(errs, "error") + ", " + count(warnings, "warning")))
	} else {
		view := startReport(r.c, r.typed+" validate", r.where(ws, len(ws.Members)))
		for _, side := range []struct {
			title, mark string
			error       bool
		}{{"Errors", "<pico-danger>" + failMark(r.c.IO) + "</pico-danger>", true}, {"Warnings", "<pico-warning>!</pico-warning>", false}} {
			var rows []reportRow
			for _, p := range problems {
				if p.Error == side.error {
					rows = append(rows, reportRow{cells: []string{side.mark, ui.Escape(p.Message)}, wrap: true})
				}
			}
			if len(rows) > 0 {
				view.section(side.title+" · "+strconv.Itoa(len(rows)), rows)
			}
		}
		view.addSummary(count(len(ws.Members), "member") + " checked")
		if errs > 0 {
			view.addSummary(badge("pico-danger", count(errs, "error")))
		}
		if warnings > 0 {
			view.addSummary(badge("pico-warning", count(warnings, "warning")))
		}
		if errs == 0 && warnings == 0 {
			view.addSummary(badge("pico-success", "no problems"))
		}
		view.flush()
	}
	if errs > 0 {
		return &ExitError{Code: 1}
	}
	return nil
}

func (r *workspaceRun) showPlan(ws *workspace.Workspace, order []*workspace.Member) error {
	command := "pico " + shellLine(r.command)
	if !drawsReports(r.c.IO) {
		for i, m := range order {
			r.c.IO.Write(ui.Escape(strconv.Itoa(i+1) + " " + m.Path + " " + m.Name + ": " + command))
		}
		return nil
	}
	members := count(len(order), "member")
	if len(order) < len(ws.Members) {
		members = strconv.Itoa(len(order)) + " of " + count(len(ws.Members), "member")
	}
	view := startReport(r.c, r.typed+" "+r.command[0], "--plan · "+members+" · "+count(r.jobs, "job"))
	var rows []reportRow
	for i, m := range order {
		rows = append(rows, reportRow{cells: []string{"<pico-muted>" + strconv.Itoa(i+1) + "</pico-muted>", ui.Escape(m.Path),
			"<pico-name>" + ui.Escape(m.Name) + "</pico-name>", ui.Escape(command)}, wrap: true})
	}
	view.section("Plan", rows)
	view.addSummary("<pico-success>"+count(len(order), "member")+"</pico-success>", "nothing ran")
	for _, cycle := range ws.Cycles() {
		view.card(ui.Card{Tone: ui.ToneWarning, Title: "Members depend on each other",
			Body: []string{ui.Escape(workspace.CycleText(cycle) + ". They run one after another in path order.")}})
	}
	view.flush()
	return nil
}
