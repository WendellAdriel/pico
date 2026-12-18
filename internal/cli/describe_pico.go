package cli

import (
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/ui"
)

// Pico's own layout for the command list and command help, as people read them in a terminal.
// Machine formats and --raw keep Composer's layout.

const tagline = "Composer-compatible PHP package manager"

// maxLabelWidth caps the label column, so one long option name does not squeeze every description.
const maxLabelWidth = 30

// maxPanelWidth keeps lines readable on very wide terminals.
const maxPanelWidth = 100

// commandGroups sorts commands by what people use them for. A command missing here lands in "Other".
var commandGroups = []struct {
	title    string
	commands []string
}{
	{"Dependencies", []string{"install", "update", "require", "remove", "reinstall", "bump", "patch", "patch-commit"}},
	{"Inspect", []string{"show", "outdated", "depends", "prohibits", "search", "browse", "licenses", "fund", "suggests", "status", "audit", "check-platform-reqs"}},
	{"Project", []string{"init", "create-project", "validate", "dump-autoload", "run-script", "exec", "archive"}},
	{"Configuration", []string{"config", "repository", "policy", "global"}},
	{"Pico", []string{"about", "diagnose", "php", "store", "clear-cache", "self-update", "completion", "help", "list"}},
}

// page collects rendered lines.
type page struct {
	lines     []string
	decorated bool
}

func (p *page) add(text string) {
	p.lines = append(p.lines, ui.Format(text, p.decorated))
}

// addWrapped adds text at Pico's indent, wrapped to width columns.
func (p *page) addWrapped(text string, width int) {
	for _, line := range wrapRenderedLine(ui.Format(text, p.decorated), width) {
		p.lines = append(p.lines, ui.Indent+line)
	}
}

func (p *page) addRendered(text string) {
	p.lines = append(p.lines, strings.Split(text, "\n")...)
}

func (p *page) String() string {
	return strings.Join(p.lines, "\n") + "\n"
}

func (d describer) newPage() *page {
	return &page{decorated: d.io.OutDecorated}
}

func (d describer) program() string {
	return programName(d.self)
}

func (d describer) panelWidth() int {
	return min(d.app.width-1-len(ui.Indent), maxPanelWidth)
}

func (d describer) panel(p *page, title string, lines []string) {
	p.addRendered(ui.Panel(title, lines, d.panelWidth(), d.io.ASCII, p.decorated))
}

// applicationPico prints the commands in one panel per group, each description cut to one line.
func (d describer) applicationPico(options describeOptions) error {
	commands, _, err := d.applicationDescription(options.namespace, false)
	if err != nil {
		return err
	}
	byName := map[string]*Command{}
	for _, command := range commands {
		byName[command.Name] = command
	}

	type group struct {
		title    string
		commands []*Command
	}
	var groups []group
	placed := map[string]bool{}
	for _, g := range commandGroups {
		var list []*Command
		for _, name := range g.commands {
			if command, ok := byName[name]; ok {
				list = append(list, command)
				placed[name] = true
			}
		}
		if len(list) > 0 {
			groups = append(groups, group{g.title, list})
		}
	}
	var other []*Command
	for _, command := range commands {
		if !placed[command.Name] {
			other = append(other, command)
		}
	}
	if len(other) > 0 {
		groups = append(groups, group{"Other", other})
	}

	nameWidth, aliasWidth := 0, 0
	for _, command := range commands {
		nameWidth = max(nameWidth, ansi.StringWidth(command.Name))
		aliasWidth = max(aliasWidth, ansi.StringWidth(strings.Join(command.Aliases, ", ")))
	}
	// On a narrow terminal the description moves under the name instead of being cut to a few letters.
	descWidth := d.panelWidth() - 4 - nameWidth - 3 - aliasWidth - 3
	stacked := descWidth < 24
	if stacked {
		descWidth = max(d.panelWidth()-6, 10)
	}

	p := d.newPage()
	version := strings.TrimSpace(d.app.version + " " + d.app.date)
	d.io.WriteHeader(ui.Header(d.app.name, "", version) + "   " + tagline)
	p.add("")
	p.addWrapped("<pico-heading>Usage</pico-heading>  "+d.program()+" <pico-name>\\<command></pico-name> <pico-muted>[options] [arguments]</pico-muted>", d.panelWidth())
	p.add("")
	for _, g := range groups {
		var lines []string
		for _, command := range g.commands {
			aliases := strings.Join(command.Aliases, ", ")
			description := ansi.Truncate(ui.Format(projectFileText(strings.TrimSpace(lineBreaks.ReplaceAllString(command.Description, " ")), p.decorated), false), descWidth, "…")
			if stacked {
				name := "<pico-name>" + command.Name + "</pico-name>"
				if aliases != "" {
					name += "<pico-muted>, " + aliases + "</pico-muted>"
				}
				lines = append(lines, ui.Format(name, p.decorated), "  "+description)
				continue
			}
			lines = append(lines, ui.Format("<pico-name>"+command.Name+"</pico-name>", p.decorated)+
				strings.Repeat(" ", nameWidth-ansi.StringWidth(command.Name)+3)+
				ui.Format("<pico-muted>"+aliases+"</pico-muted>", p.decorated)+
				strings.Repeat(" ", aliasWidth-ansi.StringWidth(aliases)+3)+
				description)
		}
		d.panel(p, g.title, lines)
	}
	p.add("")
	p.addWrapped("<pico-muted>Run \""+d.program()+" help \\<command>\" for a command's options, including the global ones.</pico-muted>", d.panelWidth())
	d.io.WriteRaw(p.String())
	return nil
}

// commandPico prints one command's help: description, then panels for usage, arguments, options,
// global options, and the long help text.
// otherFiles are Composer's phrases about a file other than the project's own: one the user passes, the
// project create-project makes, the global project's, or the one pico init --force converts.
var otherFiles = []string{
	"Converts composer.json into pico.yaml", "a different composer.json or config.json", "path to composer.json file",
	"custom repository in the composer.json", "package(s) to composer.json after installing",
	"with a composer.json file it installs", "composer.json or the environmental variable",
}

// projectFileText names the project's own files in Composer's text, on a color terminal only (decision 0014).
func projectFileText(text string, decorated bool) string {
	if !decorated {
		return text
	}
	for _, phrase := range otherFiles {
		if strings.Contains(text, phrase) {
			return text
		}
	}
	return ui.NameProjectFiles(text)
}

func (d describer) commandPico(command *Command) {
	p := d.newPage()
	inner := d.panelWidth() - 4
	d.io.WriteHeader(ui.Header(d.program(), command.Name, ""))
	if command.Description != "" {
		p.add("")
		for _, line := range wrap(ui.Format(projectFileText(command.Description, p.decorated), p.decorated), d.panelWidth()-2) {
			p.lines = append(p.lines, "  "+line)
		}
	}
	p.add("")

	usage := []string{ui.Format(d.program()+" "+ui.Escape(command.synopsis(true)), p.decorated)}
	for _, alias := range command.Aliases {
		usage = append(usage, ui.Format(d.program()+" "+alias+" <pico-muted>(alias)</pico-muted>", p.decorated))
	}
	for _, extra := range command.Usages {
		usage = append(usage, ui.Format(d.program()+" "+ui.Escape(extra), p.decorated))
	}
	d.panel(p, "Usage", wrapAll(usage, inner))

	if len(command.Definition.Arguments) > 0 {
		var list []row
		for _, a := range command.Definition.Arguments {
			text := a.Description
			if hasDefault(a.Default) {
				text += " <pico-muted>(default: " + defaultValueText(a.Default) + ")</pico-muted>"
			}
			list = append(list, row{"<pico-name>" + a.Name + "</pico-name>", ansi.StringWidth(a.Name), text})
		}
		d.panel(p, "Arguments", rowLines(list, inner, p.decorated))
	}
	var own []Option
	for _, o := range command.Definition.Options {
		if !slices.ContainsFunc(d.app.global.Options, func(g Option) bool { return g.Name == o.Name }) {
			own = append(own, o)
		}
	}
	if len(own) > 0 {
		d.panel(p, "Options", rowLines(optionRows(own), inner, p.decorated))
	}
	d.panel(p, "Global options", rowLines(optionRows(d.app.global.Options), inner, p.decorated))
	if help := command.processedHelp(d.self, d.app.path); help != "" && help != command.Description {
		var lines []string
		for line := range strings.SplitSeq(strings.TrimRight(help, "\n"), "\n") {
			lines = append(lines, wrap(ui.Format(projectFileText(line, p.decorated), p.decorated), inner)...)
		}
		d.panel(p, "Details", lines)
	}
	d.io.WriteRaw(p.String())
}

// row is one entry of a two-column list: a label with tags, its printed width, and a description with tags.
type row struct {
	label string
	width int
	text  string
}

// rowLines aligns labels and wraps descriptions to width. A label wider than the column cap puts its
// description on the next line instead of widening every row.
func rowLines(rows []row, width int, decorated bool) []string {
	labelWidth := 0
	for _, r := range rows {
		if r.width <= maxLabelWidth {
			labelWidth = max(labelWidth, r.width)
		}
	}
	column := labelWidth + 3
	// Too narrow for a text column beside the labels: each text goes under its label.
	stacked := width-column < 20
	if stacked {
		column = 4
	}
	indent := strings.Repeat(" ", column)
	var lines []string
	for _, r := range rows {
		label := ui.Format(r.label, decorated)
		text := wrap(ui.Format(projectFileText(strings.TrimSpace(lineBreaks.ReplaceAllString(r.text, " ")), decorated), decorated), max(width-column, 20))
		if stacked {
			lines = append(lines, label)
			for _, part := range text {
				lines = append(lines, indent+part)
			}
			continue
		}
		if r.width > labelWidth {
			lines = append(lines, label)
			label = indent
		} else {
			label += strings.Repeat(" ", column-r.width)
		}
		for i, part := range text {
			if i > 0 {
				label = indent
			}
			lines = append(lines, label+part)
		}
	}
	return lines
}

func optionRows(options []Option) []row {
	list := make([]row, 0, len(options))
	for _, o := range options {
		var names []string
		if o.Shortcut != "" {
			for shortcut := range strings.SplitSeq(o.Shortcut, "|") {
				names = append(names, "-"+shortcut)
			}
		}
		names = append(names, "--"+o.Name)
		if o.Negatable {
			names = append(names, "--no-"+o.Name)
		}
		label := strings.Join(names, ", ")
		value := ""
		if o.AcceptValue {
			value = " <value>"
			if o.valueOptional() {
				value = " [<value>]"
			}
		}
		text := o.Description
		if o.AcceptValue && hasDefault(o.Default) {
			text += " <pico-muted>(default: " + defaultValueText(o.Default) + ")</pico-muted>"
		}
		if o.Array {
			text += " <pico-muted>(repeatable)</pico-muted>"
		}
		list = append(list, row{
			label: "<pico-name>" + label + "</pico-name><pico-muted>" + ui.Escape(value) + "</pico-muted>",
			width: ansi.StringWidth(label + value),
			text:  text,
		})
	}
	return list
}

// wrap breaks rendered text at spaces into lines of at most width columns, keeping its styles. Only a
// word longer than the line is cut, so option names such as --optimize-autoloader stay whole.
// ansi.Wordwrap also breaks at hyphens, which would split option names.
func wrap(text string, width int) []string {
	width = max(width, 10)
	var lines []string
	line, lineWidth := "", 0
	for word := range strings.SplitSeq(text, " ") {
		wordWidth := ansi.StringWidth(word)
		if lineWidth > 0 && lineWidth+1+wordWidth > width {
			lines = append(lines, line)
			line, lineWidth = "", 0
		}
		if lineWidth > 0 {
			line += " "
			lineWidth++
		}
		if wordWidth > width {
			parts := strings.Split(ansi.Hardwrap(word, width, true), "\n")
			lines = append(lines, parts[:len(parts)-1]...)
			word = parts[len(parts)-1]
			wordWidth = ansi.StringWidth(word)
		}
		line += word
		lineWidth += wordWidth
	}
	return append(lines, line)
}

func wrapAll(lines []string, width int) []string {
	var out []string
	for _, line := range lines {
		out = append(out, wrap(line, width)...)
	}
	return out
}
