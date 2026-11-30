package cli

import (
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// writeMarkdown passes the text through the formatter without colors, as Symfony's MarkdownDescriptor does,
// so style tags in help text are removed.
func (d describer) writeMarkdown(text string) {
	d.io.WriteRaw(ui.Format(text, false))
}

func (d describer) applicationMarkdown(options describeOptions) error {
	commands, namespaces, err := d.applicationDescription(options.namespace, false)
	if err != nil {
		return err
	}
	byName := map[string]*Command{}
	for _, command := range commands {
		byName[command.Name] = command
	}
	title := d.app.name + " " + d.app.displayVersion()
	var b strings.Builder
	b.WriteString(title + "\n" + strings.Repeat("=", ansi.StringWidth(title)))
	for _, group := range namespaces {
		if group.id != globalNamespace {
			b.WriteString("\n\n**" + group.id + ":**")
		}
		b.WriteString("\n\n")
		lines := make([]string, 0, len(group.commands))
		for _, name := range group.commands {
			lines = append(lines, "* [`"+name+"`](#"+strings.ReplaceAll(d.app.registry.byName[name].Name, ":", "")+")")
		}
		b.WriteString(strings.Join(lines, "\n"))
	}
	for _, command := range commands {
		b.WriteString("\n\n" + d.commandMarkdown(command, options.short))
	}
	d.writeMarkdown(b.String())
	return nil
}

func (d describer) commandMarkdown(command *Command, short bool) string {
	var b strings.Builder
	b.WriteString("`" + command.Name + "`\n" + strings.Repeat("-", ansi.StringWidth(command.Name)+2) + "\n\n")
	if command.Description != "" {
		b.WriteString(command.Description + "\n\n")
	}
	b.WriteString("### Usage\n\n")
	if short {
		for _, alias := range command.Aliases {
			b.WriteString("* `" + alias + "`\n")
		}
		return b.String()
	}
	for _, usage := range d.usages(command, true) {
		b.WriteString("* `" + usage + "`\n")
	}
	if help := command.processedHelp(d.self, d.app.path); help != "" {
		b.WriteString("\n" + help)
	}
	definition := d.fullDefinition(command)
	if len(definition.Arguments) == 0 && len(definition.Options) == 0 {
		return b.String()
	}
	b.WriteString("\n\n")
	if len(definition.Arguments) > 0 {
		b.WriteString("### Arguments")
		for _, a := range definition.Arguments {
			b.WriteString("\n\n" + argumentMarkdown(a))
		}
	}
	if len(definition.Options) > 0 {
		if len(definition.Arguments) > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("### Options")
		for _, o := range definition.Options {
			b.WriteString("\n\n" + optionMarkdown(o))
		}
	}
	return b.String()
}

func argumentMarkdown(a Argument) string {
	name := a.Name
	if name == "" {
		name = "<none>"
	}
	return "#### `" + name + "`\n\n" + markdownDescription(a.Description) +
		"* Is required: " + yesNo(a.Required) + "\n" +
		"* Is array: " + yesNo(a.Array) + "\n" +
		"* Default: `" + varExport(a.Default) + "`"
}

func optionMarkdown(o Option) string {
	name := "--" + o.Name
	if o.Negatable {
		name += "|--no-" + o.Name
	}
	if o.Shortcut != "" {
		name += "|-" + strings.ReplaceAll(o.Shortcut, "|", "|-")
	}
	return "#### `" + name + "`\n\n" + markdownDescription(o.Description) +
		"* Accept value: " + yesNo(o.AcceptValue) + "\n" +
		"* Is value required: " + yesNo(o.ValueRequired) + "\n" +
		"* Is multiple: " + yesNo(o.Array) + "\n" +
		"* Is negatable: " + yesNo(o.Negatable) + "\n" +
		"* Default: `" + varExport(o.Default) + "`"
}

func markdownDescription(description string) string {
	if description == "" {
		return ""
	}
	return lineBreaks.ReplaceAllString(description, "\n") + "\n\n"
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// varExport writes a default as PHP's var_export does, with newlines removed.
func varExport(value any) string {
	switch v := value.(type) {
	case bool:
		if v {
			return "true"
		}
		return "false"
	case phpValue:
		return strings.ReplaceAll(exportPHP(v.value, ""), "\n", "")
	case string:
		return strings.ReplaceAll(phpQuote(v), "\n", "")
	case []string:
		var b strings.Builder
		b.WriteString("array (")
		for i, item := range v {
			b.WriteString("  " + strconv.Itoa(i) + " => " + phpQuote(item) + ",")
		}
		b.WriteString(")")
		return strings.ReplaceAll(b.String(), "\n", "")
	}
	return "NULL"
}

// exportPHP is var_export for a decoded PHP value; indent is the nesting of an array inside another.
func exportPHP(value any, indent string) string {
	switch v := value.(type) {
	case *phpjson.Array:
		var b strings.Builder
		if indent != "" {
			b.WriteString("\n" + indent)
		}
		b.WriteString("array (\n")
		for i, key := range v.Keys() {
			name := strconv.FormatInt(key.Int(), 10)
			if !key.IsInt() {
				name = phpQuote(key.String())
			}
			b.WriteString(indent + "  " + name + " => " + exportPHP(v.Values()[i], indent+"  ") + ",\n")
		}
		b.WriteString(indent + ")")
		return b.String()
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		text := phpjson.FormatFloat(v, true)
		if !strings.ContainsAny(text, ".EN") {
			text += ".0"
		}
		return text
	case string:
		return phpQuote(v)
	}
	return varExport(value)
}

func phpQuote(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}
