package yamlfile

import (
	"errors"
	"testing"
)

// Parse errors name the line, and the column when the parser knows it, and draw as a card.
func TestParseReportsWhere(t *testing.T) {
	cases := []struct {
		data         string
		line, column int
	}{
		{"a: 1\nb: [1, 2\n", 3, 0},
		{"a: 1\n  b: 2\n", 2, 0},
		{"a: 1\na: 2\n", 2, 1},
		{"a: &x 1\nb: *x\n", 1, 4},
		{"a: !!str 1\n", 1, 4},
		{"- a\n---\n- b\n", 2, 0},
		{"a:\n\tb: 1\n", 2, 0},
	}
	for _, c := range cases {
		_, err := Parse("pico.yaml", []byte(c.data))
		var e *Error
		if !errors.As(err, &e) {
			t.Errorf("%q: %v", c.data, err)
			continue
		}
		if e.Line != c.line || c.column != 0 && e.Column != c.column {
			t.Errorf("%q: line %d, column %d (%s); want %d, %d", c.data, e.Line, e.Column, e.Message, c.line, c.column)
		}
		if card := e.Card(); card.Title != "pico.yaml has an error" || len(card.Body) != 1 || len(card.Try) != 1 {
			t.Errorf("%q: card %+v", c.data, card)
		}
	}
}
