package manifest

import (
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/manifestname"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/yamlfile"
)

// encodeYAML writes the top-level mapping with a blank line between groups and around multi-line entries.
func encodeYAML(root phpjson.Value) []byte {
	var b strings.Builder
	previousMultiline := false
	for i, key := range root.Keys {
		var entry strings.Builder
		yamlfile.WriteEntry(&entry, "", key, root.Values[i])
		multiline := strings.Count(entry.String(), "\n") > 1
		if i > 0 && (multiline || previousMultiline || slices.Contains(groups, key) || !slices.Contains(yamlOrder, key) && slices.Contains(yamlOrder, root.Keys[i-1])) {
			b.WriteByte('\n')
		}
		b.WriteString(entry.String())
		previousMultiline = multiline
	}
	return []byte(b.String())
}

// jsonNumber is the number syntax composer.json can hold.
var jsonNumber = lazyregexp.New(`^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][-+]?[0-9]+)?$`)

func fromNode(n *yaml.Node) (phpjson.Value, error) { return Value(manifestname.DefaultYAML, n) }

// Value reads YAML from file into JSON data. Scalars take their YAML types; a number must be written as
// JSON would write it, so it reads back the same.
func Value(file string, n *yaml.Node) (phpjson.Value, error) {
	switch n.Kind {
	case yaml.MappingNode:
		v := phpjson.Value{Kind: '{'}
		for i := 0; i < len(n.Content); i += 2 {
			item, err := Value(file, n.Content[i+1])
			if err != nil {
				return v, err
			}
			v.Keys, v.Values = append(v.Keys, n.Content[i].Value), append(v.Values, item)
		}
		return v, nil
	case yaml.SequenceNode:
		v := phpjson.Value{Kind: '['}
		for _, child := range n.Content {
			item, err := Value(file, child)
			if err != nil {
				return v, err
			}
			v.Values = append(v.Values, item)
		}
		return v, nil
	}
	switch n.ShortTag() {
	case "!!bool":
		var b bool
		if err := n.Decode(&b); err != nil {
			return phpjson.Value{}, yamlfile.Errorf(file, n, "%s is not a boolean", n.Value)
		}
		if b {
			return phpjson.Value{Kind: 't'}, nil
		}
		return phpjson.Value{Kind: 'f'}, nil
	case "!!null":
		return phpjson.Value{Kind: 'n'}, nil
	case "!!int", "!!float":
		if !jsonNumber.MatchString(n.Value) {
			return phpjson.Value{}, yamlfile.Errorf(file, n, "write %s as a decimal number, or quote it to make it a string", n.Value)
		}
		return phpjson.Value{Kind: '0', Text: n.Value}, nil
	}
	return phpjson.Value{Kind: '"', Text: n.Value}, nil
}
