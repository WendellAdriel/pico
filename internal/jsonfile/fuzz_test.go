package jsonfile

import (
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

var packageName = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)

var jsonSeeds = []string{
	pretty, "{}", "[]", "", "null", `{"a":1}`, "{\r\n    \"require\": {\r\n        \"a/b\": \"^1\"\r\n    }\r\n}",
	`{"require": {}, "require-dev": []}`, `{"a": "\u00e9\ud83d\ude00", "b": [1, 2.5, -0, 1e400], "c": {"": null}}`,
	"{\n\t\"require\": {\n\t\t\"a/b\": \"1.0\"\n\t}\n}", `{"require": {"A/B": "1", "a/b": "2"}}`, `{"a": "\"}", "require": {"x/y": "*"}}`,
	`{"a":1,}`, `{"a" 1}`, "{\"a\": \"\xff\"}", `{"a": [`, `{"require": {"a/b": "^1" /* c */}}`,
}

// FuzzParseJSON checks that ParseJSON never panics or hangs, and that what it decodes reaches a fixed point
// when encoded and decoded again.
func FuzzParseJSON(f *testing.F) {
	for _, seed := range jsonSeeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		_ = DetectIndenting(input)
		data, err := ParseJSON(input, "composer.json")
		if err != nil || data == nil {
			return
		}
		encoded, err := Encode(data, DetectIndenting(input))
		if err != nil {
			return
		}
		// The second encoding is the fixed point, not the first: as in PHP, -0.0 encodes to -0, which decodes to
		// the integer 0.
		again, err := ParseJSON(encoded, "")
		if err != nil {
			t.Fatalf("%q encodes to %q, which does not parse: %v", input, encoded, err)
		}
		second, err := Encode(again, DetectIndenting(input))
		if err != nil {
			t.Fatalf("%q encodes to %q, which does not encode again: %v", input, encoded, err)
		}
		third, err := ParseJSON(second, "")
		if err != nil {
			t.Fatalf("%q encodes to %q, which does not parse: %v", input, second, err)
		}
		if reencoded, err := Encode(third, DetectIndenting(input)); err != nil || reencoded != second {
			t.Fatalf("%q encodes to %q, then %q, then %q (%v)", input, encoded, second, reencoded, err)
		}
	})
}

// FuzzManipulatorLinks adds and removes a link in each link section. An edit the manipulator declines leaves
// the text byte for byte; one it makes leaves valid JSON in which only that link changed.
func FuzzManipulatorLinks(f *testing.F) {
	for _, seed := range jsonSeeds {
		f.Add(seed, "monolog/monolog", "^3.1", false, false)
		f.Add(seed, "new/pkg", "dev-main as 1.0", true, true)
	}
	f.Fuzz(func(t *testing.T, contents, pkg, constraint string, dev, sortPackages bool) {
		// Composer writes a constraint that replaces an existing one unescaped, so a constraint that needs
		// escaping breaks the file in both; callers pass parsed constraints, which never do.
		if !utf8.ValidString(constraint) || EncodeValue(constraint) != `"`+constraint+`"` {
			return
		}
		// Package names hold only letters, digits and _.-/; JsonManipulator puts the name in an extended
		// pattern, so others, such as a space or a colon, match other text in Composer too.
		if !packageName.MatchString(pkg) {
			return
		}
		typ := "require"
		if dev {
			typ = "require-dev"
		}
		for _, remove := range []bool{false, true} {
			m, err := NewManipulator(contents)
			if err != nil {
				return
			}
			// Text the linter accepts but json_decode does not, such as a form feed between tokens, decodes to
			// null; Composer then fails with a TypeError, so there is no behavior to hold Pico to.
			if data, err := ParseJSON(m.contents, ""); err != nil || data == nil {
				return
			}
			before, err := m.decode()
			if err != nil {
				return
			}
			// Links are strings in a valid composer.json; JsonManipulator's case-insensitive matching assumes it.
			if !stringLinks(before, typ) {
				return
			}
			original := m.Contents()
			// JSON allows a repeated key, of which decoding keeps the last and the manipulator edits the first.
			if strings.Count(original, `"`+typ+`"`) > 1 {
				return
			}
			changed, err := m.Apply(func(m *Manipulator) (bool, error) {
				if remove {
					return m.RemoveLink(typ, pkg)
				}
				return m.AddLink(typ, pkg, constraint, sortPackages)
			})
			if err != nil || !changed {
				if m.Contents() != original {
					t.Fatalf("a declined edit changed %q to %q", original, m.Contents())
				}
				continue
			}
			after, err := m.decode()
			if err != nil {
				t.Fatalf("editing %q gave %q, which does not parse: %v", original, m.Contents(), err)
			}
			// With the name twice in the file, as JSON allows, removing takes only the first.
			if remove && strings.Count(original, EncodeValue(pkg)) > 1 {
				continue
			}
			checkOnlyLinkChanged(t, before, after, typ, pkg, constraint, remove, m.Contents())
		}
	})
}

func checkOnlyLinkChanged(t *testing.T, before, after *phpjson.Array, typ, pkg, constraint string, remove bool, contents string) {
	t.Helper()
	for _, key := range append(before.Keys(), after.Keys()...) {
		name := key.String()
		if name == typ {
			continue
		}
		if !phpjson.Equal(get(before, key), get(after, key)) {
			t.Fatalf("editing %s %q changed %q:\n%s", typ, pkg, name, contents)
		}
	}
	links, _ := after.Value(typ).(*phpjson.Array)
	wantBefore, _ := before.Value(typ).(*phpjson.Array)
	found := false
	if links != nil {
		for _, key := range links.Keys() {
			name := key.String()
			// Adding matches the name case-insensitively; removing, like removeSubNode, only the exact name.
			if name == pkg || !remove && strings.EqualFold(name, pkg) {
				found = true
				if !remove && get(links, key) != constraint {
					t.Fatalf("%s %q is %v, want %q:\n%s", typ, pkg, get(links, key), constraint, contents)
				}
				continue
			}
			if wantBefore == nil || !phpjson.Equal(get(wantBefore, key), get(links, key)) {
				t.Fatalf("editing %s %q changed %q:\n%s", typ, pkg, name, contents)
			}
		}
	}
	if found == remove {
		t.Fatalf("after editing %s %q (remove %v) the link is present: %v\n%s", typ, pkg, remove, found, contents)
	}
}

func get(a *phpjson.Array, key phpjson.Key) any {
	v, _ := a.Get(key)
	return v
}

func stringLinks(data *phpjson.Array, typ string) bool {
	links, ok := data.Value(typ).(*phpjson.Array)
	if !ok {
		return data.Value(typ) == nil
	}
	for _, v := range links.Values() {
		if _, ok := v.(string); !ok {
			return false
		}
	}
	return true
}
