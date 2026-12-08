package manifest

import (
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/WendellAdriel/pico/internal/manifestname"
	"github.com/WendellAdriel/pico/internal/yamlfile"
)

// yamlNames are the pico.yaml keys of composer.json keys whose names differ.
var yamlNames = map[string]string{
	"require":           "dependencies",
	"require-dev":       "dev-dependencies",
	"autoload-dev":      "dev-autoload",
	"minimum-stability": "stability",
}

// Locate finds the pico.yaml line of a composer.json property path, such as require.acme/lib or
// autoload.psr-4, as the validator names it. It returns the line of the deepest part it finds, or 0.
func Locate(picoYAML []byte, property string) int {
	root, err := yamlfile.Parse(manifestname.DefaultYAML, picoYAML)
	if err != nil || root == nil || root.Kind != yaml.MappingNode {
		return 0
	}
	parts := strings.Split(property, ".")
	top, rest := parts[0], parts[1:]
	switch {
	case top == "require" && len(rest) > 0 && rest[0] == "php" && child(root, "php") != nil:
		return line(child(root, "php"))
	case top == "require" && len(rest) > 0 && strings.HasPrefix(rest[0], "ext-") && child(root, "extensions") != nil:
		extensions := child(root, "extensions")
		if item := child(extensions.value, strings.TrimPrefix(rest[0], "ext-")); item != nil {
			return line(item)
		}
		return line(extensions)
	}
	key := top
	if name, ok := yamlNames[top]; ok && child(root, name) != nil {
		key = name
	}
	node := child(root, key)
	if node == nil {
		return 0
	}
	found := line(node)
	if (top == "autoload" || top == "autoload-dev") && len(rest) > 0 && rest[0] == "psr-4" && child(node.value, "psr-4") == nil {
		rest = rest[1:]
	}
	for value := node.value; len(rest) > 0; {
		next, used := descend(value, rest)
		if next == nil {
			break
		}
		found, value, rest = line(next), next.value, rest[used:]
	}
	return found
}

// located is a key and its value, or a list item, which has no key.
type located struct {
	key, value *yaml.Node
}

// child finds a mapping key, or a list item that is that scalar, as in extensions: [intl].
func child(node *yaml.Node, key string) *located {
	switch node.Kind {
	case yaml.MappingNode:
		for i := 0; i < len(node.Content); i += 2 {
			if node.Content[i].Value == key {
				return &located{key: node.Content[i], value: node.Content[i+1]}
			}
		}
	case yaml.SequenceNode:
		for _, item := range node.Content {
			if item.Kind == yaml.ScalarNode && item.Value == key {
				return &located{value: item}
			}
		}
	}
	return nil
}

// descend takes the next key from parts, trying keys with dots first, since package names and
// namespaces can hold them, and returns how many parts it used.
func descend(n *yaml.Node, parts []string) (*located, int) {
	if n.Kind == yaml.SequenceNode {
		if i, err := strconv.Atoi(parts[0]); err == nil && i >= 0 && i < len(n.Content) {
			return &located{value: n.Content[i]}, 1
		}
	}
	for used := len(parts); used > 0; used-- {
		if found := child(n, strings.Join(parts[:used], ".")); found != nil {
			return found, used
		}
	}
	return nil, 0
}

func line(l *located) int {
	if l.key != nil {
		return l.key.Line
	}
	return l.value.Line
}
