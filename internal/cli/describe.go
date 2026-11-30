package cli

import (
	"sort"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// describer writes help for commands and the command list in Symfony Console's four formats.
// json, xml, and md match Composer byte for byte. txt is for people and uses Pico's styles.
type describer struct {
	app  *App
	io   *ui.IO
	self string
}

type describeOptions struct {
	format    string
	raw       bool
	namespace string
	short     bool
}

const globalNamespace = "_global"

var lineBreaks = lazyregexp.New(`\s*[\r\n]\s*`)

// namespaceGroup is one namespace of ApplicationDescription, with command names and aliases sorted.
type namespaceGroup struct {
	id       string
	commands []string
}

// applicationDescription follows Symfony's ApplicationDescription.
func (d describer) applicationDescription(namespace string, showHidden bool) ([]*Command, []namespaceGroup, error) {
	registry := d.app.registry
	if namespace != "" {
		found, err := registry.findNamespace(namespace)
		if err != nil {
			return nil, nil, err
		}
		namespace = found
	}
	groups := map[string][]string{}
	for _, name := range registry.order {
		if namespace != "" && extractNamespace(name, strings.Count(namespace, ":")+1) != namespace {
			continue
		}
		key := extractNamespace(name, 1)
		if key == "" {
			key = globalNamespace
		}
		groups[key] = append(groups[key], name)
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		if key != globalNamespace {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	if _, ok := groups[globalNamespace]; ok {
		keys = append([]string{globalNamespace}, keys...)
	}

	var commands []*Command
	var namespaces []namespaceGroup
	for _, key := range keys {
		names := groups[key]
		sort.Strings(names)
		var visible []string
		for _, name := range names {
			command := registry.byName[name]
			if command.Name == "" || (!showHidden && command.Hidden) {
				continue
			}
			if command.Name == name {
				commands = append(commands, command)
			}
			visible = append(visible, name)
		}
		namespaces = append(namespaces, namespaceGroup{id: key, commands: visible})
	}
	return commands, namespaces, nil
}

func extractNamespace(name string, limit int) string {
	parts := strings.Split(name, ":")
	parts = parts[:len(parts)-1]
	if limit < len(parts) {
		parts = parts[:limit]
	}
	return strings.Join(parts, ":")
}

func (d describer) describeApplication(options describeOptions) error {
	switch options.format {
	case "json":
		return d.applicationJSON(options)
	case "xml":
		return d.applicationXML(options)
	case "md":
		return d.applicationMarkdown(options)
	case "txt":
		if options.raw {
			return d.applicationText(options)
		}
		return d.applicationPico(options)
	}
	return consoleErrorf(`Unsupported format "%s".`, options.format).titled(ui.Escape("Unknown format "+options.format), "Use txt, json, xml or md.")
}

func (d describer) describeCommand(command *Command, options describeOptions) error {
	switch options.format {
	case "json":
		d.io.WriteRaw(string(phpjson.EncodePHPArray(d.commandJSON(command, options.short))))
	case "xml":
		d.io.WriteRaw(xmlDocument(d.commandXML(command, options.short)))
	case "md":
		d.writeMarkdown(d.commandMarkdown(command, options.short))
	case "txt":
		if options.raw {
			d.commandText(command, options)
		} else {
			d.commandPico(command)
		}
	default:
		return consoleErrorf(`Unsupported format "%s".`, options.format).titled(ui.Escape("Unknown format "+options.format), "Use txt, json, xml or md.")
	}
	return nil
}

// fullDefinition is the command's definition plus the application options, without the application arguments.
func (d describer) fullDefinition(command *Command) Definition {
	return command.Definition.withOptions(d.app.global.Options)
}

func (d describer) usages(command *Command, aliasesFirst bool) []string {
	usages := []string{command.synopsis(false)}
	if aliasesFirst {
		return append(append(usages, command.Aliases...), command.Usages...)
	}
	return append(append(usages, command.Usages...), command.Aliases...)
}

// JSON

func (d describer) applicationJSON(options describeOptions) error {
	commands, namespaces, err := d.applicationDescription(options.namespace, true)
	if err != nil {
		return err
	}
	data := object()
	data.add("application", object().add("name", text(d.app.name)).add("version", text(d.app.displayVersion())).value())
	list := phpjson.Value{Kind: '['}
	for _, command := range commands {
		list.Values = append(list.Values, d.commandJSON(command, options.short))
	}
	data.add("commands", list)
	if options.namespace != "" {
		data.add("namespace", text(options.namespace))
	} else {
		groups := phpjson.Value{Kind: '['}
		for _, group := range namespaces {
			groups.Values = append(groups.Values, object().add("id", text(group.id)).add("commands", texts(group.commands)).value())
		}
		data.add("namespaces", groups)
	}
	d.io.WriteRaw(string(phpjson.EncodePHPArray(data.value())))
	return nil
}

func (d describer) commandJSON(command *Command, short bool) phpjson.Value {
	data := object().add("name", text(command.Name)).add("description", text(command.Description))
	if short {
		data.add("usage", texts(command.Aliases))
	} else {
		definition := d.fullDefinition(command)
		arguments, options := object(), object()
		for _, a := range definition.Arguments {
			arguments.add(a.Name, object().
				add("name", text(a.Name)).
				add("is_required", boolean(a.Required)).
				add("is_array", boolean(a.Array)).
				add("description", text(lineBreaks.ReplaceAllString(a.Description, " "))).
				add("default", defaultJSON(a.Default)).value())
		}
		for _, o := range definition.Options {
			options.add(o.Name, optionJSON(o))
			if o.Negatable {
				options.add("no-"+o.Name, negatedOptionJSON(o))
			}
		}
		data.add("usage", texts(d.usages(command, false))).
			add("help", text(command.processedHelp(d.self, d.app.path))).
			add("definition", object().add("arguments", arguments.value()).add("options", options.value()).value())
	}
	return data.add("hidden", boolean(command.Hidden)).value()
}

func optionJSON(o Option) phpjson.Value {
	shortcut := ""
	if o.Shortcut != "" {
		shortcut = "-" + strings.ReplaceAll(o.Shortcut, "|", "|-")
	}
	return object().
		add("name", text("--"+o.Name)).
		add("shortcut", text(shortcut)).
		add("accept_value", boolean(o.AcceptValue)).
		add("is_value_required", boolean(o.ValueRequired)).
		add("is_multiple", boolean(o.Array)).
		add("description", text(lineBreaks.ReplaceAllString(o.Description, " "))).
		add("default", defaultJSON(o.Default)).value()
}

func negatedOptionJSON(o Option) phpjson.Value {
	return object().
		add("name", text("--no-"+o.Name)).
		add("shortcut", text("")).
		add("accept_value", boolean(false)).
		add("is_value_required", boolean(false)).
		add("is_multiple", boolean(false)).
		add("description", text(`Negate the "--`+o.Name+`" option`)).
		add("default", boolean(false)).value()
}

func defaultJSON(value any) phpjson.Value {
	switch v := value.(type) {
	case bool:
		return boolean(v)
	case phpValue:
		// json_encode drops a float's zero fraction, which the host kept.
		if value, err := phpjson.Parse([]byte(phpjson.MustEncode(v.value, 0))); err == nil {
			return value
		}
	case string:
		return text(v)
	case []string:
		return texts(v)
	}
	return phpjson.Value{Kind: 'n'}
}

// objectBuilder keeps keys in insertion order, as PHP arrays do.
type objectBuilder struct {
	v *phpjson.Value
}

func object() objectBuilder {
	return objectBuilder{&phpjson.Value{Kind: '{'}}
}

func (b objectBuilder) add(key string, value phpjson.Value) objectBuilder {
	b.v.Keys = append(b.v.Keys, key)
	b.v.Values = append(b.v.Values, value)
	return b
}

func (b objectBuilder) value() phpjson.Value {
	return *b.v
}

func text(s string) phpjson.Value {
	return phpjson.Value{Kind: '"', Text: s}
}

func texts(values []string) phpjson.Value {
	list := phpjson.Value{Kind: '['}
	for _, v := range values {
		list.Values = append(list.Values, text(v))
	}
	return list
}

func boolean(b bool) phpjson.Value {
	if b {
		return phpjson.Value{Kind: 't'}
	}
	return phpjson.Value{Kind: 'f'}
}
