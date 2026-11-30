package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// textWriter collects the text descriptor's output. Raw text drops style tags, as PHP's strip_tags does.
type textWriter struct {
	b   strings.Builder
	raw bool
}

var tags = lazyregexp.New(`<[^>]*>`)

func (w *textWriter) write(content string) {
	if w.raw {
		content = tags.ReplaceAllString(content, "")
	}
	w.b.WriteString(content)
}

func (d describer) writeText(w *textWriter) {
	d.io.WriteRaw(ui.Format(w.b.String(), d.io.OutDecorated))
}

// applicationText writes the raw command list, one name and description per line, for scripts.
func (d describer) applicationText(options describeOptions) error {
	w := &textWriter{raw: true}
	commands, _, err := d.applicationDescription(options.namespace, false)
	if err != nil {
		return err
	}
	width := 0
	for _, command := range commands {
		width = max(width, ansi.StringWidth(command.Name))
		for _, alias := range command.Aliases {
			width = max(width, ansi.StringWidth(alias))
		}
	}
	if len(commands) > 0 {
		width += 2
	}
	for _, command := range commands {
		w.write(fmt.Sprintf("%-*s %s\n", width, command.Name, command.Description))
	}
	d.writeText(w)
	return nil
}

// commandText writes a command's help without styles, laid out as Symfony's TextDescriptor does.
func (d describer) commandText(command *Command, options describeOptions) {
	w := &textWriter{raw: options.raw}
	if command.Description != "" {
		w.write("<comment>Description:</comment>\n  " + command.Description + "\n\n")
	}
	w.write("<comment>Usage:</comment>")
	for _, usage := range append([]string{command.synopsis(true)}, append(slices.Clone(command.Aliases), command.Usages...)...) {
		w.write("\n  " + ui.Escape(usage))
	}
	w.write("\n")
	definition := d.fullDefinition(command)
	if len(definition.Options) > 0 || len(definition.Arguments) > 0 {
		w.write("\n")
		describeDefinitionText(w, definition)
		w.write("\n")
	}
	if help := command.processedHelp(d.self, d.app.path); help != "" && help != command.Description {
		w.write("\n<comment>Help:</comment>\n  " + strings.ReplaceAll(help, "\n", "\n  ") + "\n")
	}
	d.writeText(w)
}

func describeDefinitionText(w *textWriter, definition Definition) {
	totalWidth := optionsWidth(definition.Options)
	for _, a := range definition.Arguments {
		totalWidth = max(totalWidth, ansi.StringWidth(a.Name))
	}
	if len(definition.Arguments) > 0 {
		w.write("<comment>Arguments:</comment>\n")
		for _, a := range definition.Arguments {
			w.write(argumentText(a, totalWidth) + "\n")
		}
	}
	if len(definition.Arguments) > 0 && len(definition.Options) > 0 {
		w.write("\n")
	}
	if len(definition.Options) == 0 {
		return
	}
	w.write("<comment>Options:</comment>")
	var later []Option
	for _, o := range definition.Options {
		if len(o.Shortcut) > 1 {
			later = append(later, o)
			continue
		}
		w.write("\n" + optionText(o, totalWidth))
	}
	for _, o := range later {
		w.write("\n" + optionText(o, totalWidth))
	}
}

func argumentText(a Argument, totalWidth int) string {
	defaultText := ""
	if hasDefault(a.Default) {
		defaultText = "<comment> [default: " + defaultValueText(a.Default) + "]</comment>"
	}
	return fmt.Sprintf("  <info>%s</info>  %s%s%s", a.Name, strings.Repeat(" ", totalWidth-len(a.Name)),
		lineBreaks.ReplaceAllString(a.Description, "\n"+strings.Repeat(" ", totalWidth+4)), defaultText)
}

func optionText(o Option, totalWidth int) string {
	defaultText := ""
	if o.AcceptValue && hasDefault(o.Default) {
		defaultText = "<comment> [default: " + defaultValueText(o.Default) + "]</comment>"
	}
	value := ""
	if o.AcceptValue {
		value = "=" + strings.ToUpper(o.Name)
		if o.valueOptional() {
			value = "[" + value + "]"
		}
	}
	synopsis := "    "
	if o.Shortcut != "" {
		synopsis = "-" + o.Shortcut + ", "
	}
	if o.Negatable {
		synopsis += "--" + o.Name + "|--no-" + o.Name
	} else {
		synopsis += "--" + o.Name + value
	}
	multiple := ""
	if o.Array {
		multiple = "<comment> (multiple values allowed)</comment>"
	}
	return fmt.Sprintf("  <info>%s</info>  %s%s%s%s", synopsis, strings.Repeat(" ", max(0, totalWidth-ansi.StringWidth(synopsis))),
		lineBreaks.ReplaceAllString(o.Description, "\n"+strings.Repeat(" ", totalWidth+4)), defaultText, multiple)
}

// optionsWidth follows TextDescriptor::calculateTotalWidthForOptions.
func optionsWidth(options []Option) int {
	total := 0
	for _, o := range options {
		length := 1 + max(ansi.StringWidth(o.Shortcut), 1) + 4 + ansi.StringWidth(o.Name)
		switch {
		case o.Negatable:
			length += 6 + ansi.StringWidth(o.Name)
		case o.AcceptValue:
			length += 1 + ansi.StringWidth(o.Name)
			if o.valueOptional() {
				length += 2
			}
		}
		total = max(total, length)
	}
	return total
}

func hasDefault(value any) bool {
	if list, ok := value.([]string); ok {
		return len(list) > 0
	}
	if v, ok := value.(phpValue); ok {
		if array, isArray := v.value.(*phpjson.Array); isArray {
			return array.Len() > 0
		}
	}
	return value != nil
}

// defaultValueText follows TextDescriptor::formatDefaultValue: JSON without escaped slashes or Unicode.
func defaultValueText(value any) string {
	var text string
	switch v := value.(type) {
	case bool:
		text = map[bool]string{true: "true", false: "false"}[v]
	case phpValue:
		value := v.value
		if array, ok := value.(*phpjson.Array); ok {
			array = array.Clone()
			for i, key := range array.Keys() {
				if item, isString := array.Values()[i].(string); isString {
					array.Set(key, ui.Escape(item))
				}
			}
			value = array
		}
		text = phpjson.MustEncode(value, phpjson.UnescapedSlashes|phpjson.UnescapedUnicode)
	case string:
		text = jsonString(ui.Escape(v))
	case []string:
		items := make([]string, len(v))
		for i, item := range v {
			items[i] = jsonString(ui.Escape(item))
		}
		text = "[" + strings.Join(items, ",") + "]"
	}
	return strings.ReplaceAll(text, `\\`, `\`)
}

func jsonString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
