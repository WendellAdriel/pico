package yamlfile

import (
	"strings"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

// lineWidth is the longest line a list of scalars stays on; a longer list gets one item per line.
const lineWidth = 100

// WriteEntry writes key: value as a block entry at indent, keeping scalars, empty collections and short
// lists of scalars on the key's line.
func WriteEntry(b *strings.Builder, indent, key string, v phpjson.Value) {
	line := indent + scalarText(key, false) + ":"
	if inline, ok := inlineText(v, len(line)+1); ok {
		b.WriteString(line + " " + inline + "\n")
		return
	}
	b.WriteString(line + "\n")
	writeChildren(b, indent+"  ", v)
}

func writeChildren(b *strings.Builder, indent string, v phpjson.Value) {
	if v.Kind == '{' {
		for i, key := range v.Keys {
			WriteEntry(b, indent, key, v.Values[i])
		}
		return
	}
	for _, item := range v.Values {
		writeItem(b, indent, item)
	}
}

func writeItem(b *strings.Builder, indent string, v phpjson.Value) {
	if inline, ok := inlineText(v, len(indent)+2); ok {
		b.WriteString(indent + "- " + inline + "\n")
		return
	}
	if v.Kind == '[' {
		b.WriteString(indent + "-\n")
		writeChildren(b, indent+"  ", v)
		return
	}
	var children strings.Builder
	writeChildren(&children, indent+"  ", v)
	b.WriteString(indent + "- " + strings.TrimPrefix(children.String(), indent+"  "))
}

// inlineText writes scalars, empty collections and short lists of scalars on the line of their key.
func inlineText(v phpjson.Value, column int) (string, bool) {
	switch v.Kind {
	case '{', '[':
		if len(v.Values) == 0 {
			if v.Kind == '{' {
				return "{}", true
			}
			return "[]", true
		}
		if v.Kind == '{' {
			return "", false
		}
		items := make([]string, len(v.Values))
		for i, item := range v.Values {
			if item.Kind == '{' || item.Kind == '[' {
				return "", false
			}
			items[i] = valueText(item, true)
		}
		text := "[" + strings.Join(items, ", ") + "]"
		return text, column+len(text) <= lineWidth
	}
	return valueText(v, false), true
}

func valueText(v phpjson.Value, flow bool) string {
	switch v.Kind {
	case '"':
		return scalarText(v.Text, flow)
	case 't':
		return "true"
	case 'f':
		return "false"
	case 'n':
		return "null"
	}
	return v.Text
}

func scalarText(s string, flow bool) string {
	var b strings.Builder
	WriteScalar(&b, s, flow)
	return b.String()
}
