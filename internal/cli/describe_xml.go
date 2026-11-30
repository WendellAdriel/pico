package cli

import (
	"strings"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

// xmlNode is a DOM element or text node, written the way libxml2 formats PHP's DOMDocument.
type xmlNode struct {
	name     string
	attrs    [][2]string
	children []*xmlNode
	text     string
	isText   bool
}

func element(name string, children ...*xmlNode) *xmlNode {
	return &xmlNode{name: name, children: children}
}

func textElement(name, text string) *xmlNode {
	return element(name, &xmlNode{isText: true, text: text})
}

func (n *xmlNode) attr(name, value string) *xmlNode {
	n.attrs = append(n.attrs, [2]string{name, value})
	return n
}

func (n *xmlNode) add(children ...*xmlNode) *xmlNode {
	n.children = append(n.children, children...)
	return n
}

func xmlDocument(root *xmlNode) string {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	root.write(&b, 0, true)
	b.WriteString("\n")
	return b.String()
}

// write follows libxml2's formatted output: an element whose children include text is written inline.
func (n *xmlNode) write(b *strings.Builder, level int, format bool) {
	if n.isText {
		b.WriteString(xmlEscape(n.text, false))
		return
	}
	b.WriteString("<" + n.name)
	for _, a := range n.attrs {
		b.WriteString(" " + a[0] + "=\"" + xmlEscape(a[1], true) + "\"")
	}
	if len(n.children) == 0 {
		b.WriteString("/>")
		return
	}
	b.WriteString(">")
	for _, child := range n.children {
		if child.isText {
			format = false
		}
	}
	for _, child := range n.children {
		if format {
			b.WriteString("\n" + strings.Repeat("  ", level+1))
		}
		child.write(b, level+1, format)
	}
	if format {
		b.WriteString("\n" + strings.Repeat("  ", level))
	}
	b.WriteString("</" + n.name + ">")
}

func xmlEscape(s string, attribute bool) string {
	replacements := []string{"&", "&amp;", "<", "&lt;", ">", "&gt;", "\r", "&#13;"}
	if attribute {
		replacements = append(replacements, "\"", "&quot;", "\n", "&#10;", "\t", "&#9;")
	}
	return strings.NewReplacer(replacements...).Replace(s)
}

func xmlFlag(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func (d describer) applicationXML(options describeOptions) error {
	commands, namespaces, err := d.applicationDescription(options.namespace, true)
	if err != nil {
		return err
	}
	root := element("symfony").attr("name", d.app.name).attr("version", d.app.displayVersion())
	list := element("commands")
	if options.namespace != "" {
		list.attr("namespace", options.namespace)
	}
	for _, command := range commands {
		list.add(d.commandXML(command, options.short))
	}
	root.add(list)
	if options.namespace == "" {
		groups := element("namespaces")
		for _, group := range namespaces {
			namespace := element("namespace").attr("id", group.id)
			for _, name := range group.commands {
				namespace.add(textElement("command", name))
			}
			groups.add(namespace)
		}
		root.add(groups)
	}
	d.io.WriteRaw(xmlDocument(root))
	return nil
}

func (d describer) commandXML(command *Command, short bool) *xmlNode {
	node := element("command").attr("id", command.Name).attr("name", command.Name).attr("hidden", xmlFlag(command.Hidden))
	usages := element("usages")
	node.add(usages, textElement("description", strings.ReplaceAll(command.Description, "\n", "\n ")))
	if short {
		for _, alias := range command.Aliases {
			usages.add(textElement("usage", alias))
		}
		return node
	}
	for _, usage := range d.usages(command, true) {
		usages.add(textElement("usage", usage))
	}
	node.add(textElement("help", strings.ReplaceAll(command.processedHelp(d.self, d.app.path), "\n", "\n ")))
	definition := d.fullDefinition(command)
	arguments, options := element("arguments"), element("options")
	for _, a := range definition.Arguments {
		arguments.add(element("argument").
			attr("name", a.Name).attr("is_required", xmlFlag(a.Required)).attr("is_array", xmlFlag(a.Array)).
			add(textElement("description", a.Description), xmlDefaults(a.Default)))
	}
	for _, o := range definition.Options {
		options.add(optionXML(o)...)
	}
	return node.add(arguments, options)
}

func optionXML(o Option) []*xmlNode {
	node := element("option").attr("name", "--"+o.Name)
	if first, _, found := strings.Cut(o.Shortcut, "|"); found {
		node.attr("shortcut", "-"+first).attr("shortcuts", "-"+strings.ReplaceAll(o.Shortcut, "|", "|-"))
	} else if o.Shortcut != "" {
		node.attr("shortcut", "-"+o.Shortcut)
	} else {
		node.attr("shortcut", "")
	}
	node.attr("accept_value", xmlFlag(o.AcceptValue)).attr("is_value_required", xmlFlag(o.ValueRequired)).attr("is_multiple", xmlFlag(o.Array))
	node.add(textElement("description", o.Description))
	if o.AcceptValue {
		node.add(xmlDefaults(o.Default))
	}
	if !o.Negatable {
		return []*xmlNode{node}
	}
	negated := element("option").attr("name", "--no-"+o.Name).attr("shortcut", "").
		attr("accept_value", "0").attr("is_value_required", "0").attr("is_multiple", "0").
		add(textElement("description", `Negate the "--`+o.Name+`" option`))
	return []*xmlNode{node, negated}
}

// xmlDefaults lists a default as Symfony does: each array item, true or false spelled out, and other values only when PHP finds them truthy.
func xmlDefaults(value any) *xmlNode {
	defaults := element("defaults")
	var values []string
	switch v := value.(type) {
	case []string:
		values = v
	case bool:
		values = []string{map[bool]string{true: "true", false: "false"}[v]}
	case phpValue:
		// createTextNode casts each value to a string; a number only counts when PHP finds it truthy.
		if array, ok := v.value.(*phpjson.Array); ok {
			for _, item := range array.Values() {
				if _, nested := item.(*phpjson.Array); !nested {
					values = append(values, phpjson.ToString(item))
				}
			}
		} else if phpjson.Truthy(v.value) {
			values = []string{phpjson.ToString(v.value)}
		}
	case string:
		if v != "" && v != "0" {
			values = []string{v}
		}
	}
	for _, v := range values {
		defaults.add(textElement("default", v))
	}
	return defaults
}
