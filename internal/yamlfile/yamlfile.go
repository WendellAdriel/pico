// Package yamlfile reads Pico's hand-edited YAML files strictly: one document, no anchors, aliases, explicit
// tags or merge keys, and no key twice in a mapping. Errors name the file and line.
package yamlfile

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/WendellAdriel/pico/internal/ui"
)

// Error is a problem at a line of a YAML file.
type Error struct {
	File         string
	Line, Column int
	Message      string
}

func (e *Error) Error() string {
	if e.Line == 0 {
		return e.File + ": " + e.Message
	}
	return fmt.Sprintf("%s: line %d: %s", e.File, e.Line, e.Message)
}

// Card draws the error with its place in the file.
func (e *Error) Card() ui.Card {
	name := ui.Escape(filepath.Base(e.File))
	place := ""
	switch {
	case e.Line > 0 && e.Column > 0:
		place = fmt.Sprintf("Line %d, column %d: ", e.Line, e.Column)
	case e.Line > 0:
		place = fmt.Sprintf("Line %d: ", e.Line)
	}
	card := ui.Card{Tone: ui.ToneError, Title: name + " has an error", Body: []string{ui.Escape(place + e.Message)}}
	if e.Line > 0 {
		card.Try = []string{fmt.Sprintf("Fix line %d of %s", e.Line, name)}
	}
	return card
}

// Errorf reports a problem at node n of file.
func Errorf(file string, n *yaml.Node, format string, args ...any) error {
	return &Error{File: file, Line: n.Line, Column: n.Column, Message: fmt.Sprintf(format, args...)}
}

// Parse reads data as one YAML document and returns its root node, or nil for an empty file.
func Parse(file string, data []byte) (*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
		return nil, nil
	} else if err != nil {
		return nil, syntaxError(file, err)
	}
	var next yaml.Node
	if err := dec.Decode(&next); !errors.Is(err, io.EOF) {
		return nil, &Error{File: file, Line: next.Line, Message: "holds more than one YAML document"}
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	root := doc.Content[0]
	return root, check(file, root)
}

// syntaxError keeps the line and column of the parser's error.
func syntaxError(file string, err error) error {
	var many *yaml.LoadErrors
	if errors.As(err, &many) && len(many.Errors) > 0 {
		err = many.Errors[0]
	}
	var one *yaml.LoadError
	if errors.As(err, &one) {
		return &Error{File: file, Line: one.Mark.Line, Column: one.Mark.Column, Message: one.Message}
	}
	return &Error{File: file, Message: strings.TrimPrefix(err.Error(), "yaml: ")}
}

func check(file string, n *yaml.Node) error {
	switch {
	case n.Kind == yaml.AliasNode:
		return Errorf(file, n, "aliases are not supported")
	case n.Anchor != "":
		return Errorf(file, n, "anchors are not supported")
	case n.Style&yaml.TaggedStyle != 0:
		return Errorf(file, n, "explicit tags are not supported")
	}
	seen := map[string]bool{}
	for i, child := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 0 {
			if child.Kind != yaml.ScalarNode || child.Value == "<<" && child.Style == 0 {
				return Errorf(file, child, "keys must be plain names")
			}
			if seen[child.Value] {
				return Errorf(file, child, "%s appears twice", child.Value)
			}
			seen[child.Value] = true
		}
		if err := check(file, child); err != nil {
			return err
		}
	}
	return nil
}

// Mapping returns the key and value pairs of a mapping node.
func Mapping(file, what string, n *yaml.Node) ([][2]*yaml.Node, error) {
	if n.Kind != yaml.MappingNode {
		return nil, Errorf(file, n, "%s must be a mapping", what)
	}
	pairs := make([][2]*yaml.Node, 0, len(n.Content)/2)
	for i := 0; i < len(n.Content); i += 2 {
		pairs = append(pairs, [2]*yaml.Node{n.Content[i], n.Content[i+1]})
	}
	return pairs, nil
}

// Bool reads a true or false scalar.
func Bool(file, what string, n *yaml.Node) (bool, error) {
	if n.Kind != yaml.ScalarNode || n.ShortTag() != "!!bool" {
		return false, Errorf(file, n, "%s must be true or false", what)
	}
	var b bool
	err := n.Decode(&b)
	return b, err
}

// String reads a string scalar. A value YAML reads as a number, boolean or null must be quoted to be a string.
func String(file, what string, n *yaml.Node) (string, error) {
	if n.Kind != yaml.ScalarNode || n.ShortTag() != "!!str" {
		return "", Errorf(file, n, "%s must be a string", what)
	}
	return n.Value, nil
}

// Strings reads a sequence of strings.
func Strings(file, what string, n *yaml.Node) ([]string, error) {
	if n.Kind != yaml.SequenceNode {
		return nil, Errorf(file, n, "%s must be a list", what)
	}
	list := make([]string, 0, len(n.Content))
	for _, item := range n.Content {
		s, err := String(file, what+" entries", item)
		if err != nil {
			return nil, err
		}
		list = append(list, s)
	}
	return list, nil
}
