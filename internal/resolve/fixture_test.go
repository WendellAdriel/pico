package resolve

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

// fixture is one upstream .test file split into its --SECTION-- parts.
type fixture struct {
	name     string
	sections map[string]string
}

var sectionMarker = regexp.MustCompile(`(?:^|\n*)--([A-Z-]+)--\n`)

// parseFixture splits a .test file as Composer's readTestFile does, rejecting sections the harness
// does not know and requiring the mandatory ones.
func parseFixture(name string, content []byte, known map[string]bool) (fixture, error) {
	text := string(content)
	f := fixture{name: name, sections: map[string]string{}}
	matches := sectionMarker.FindAllStringSubmatchIndex(text, -1)
	for i, m := range matches {
		section := text[m[2]:m[3]]
		if _, ok := known[section]; !ok {
			return f, &fixtureError{name, "must not contain a section named " + section}
		}
		end := len(text)
		if i+1 < len(matches) {
			end = matches[i+1][0]
		}
		f.sections[section] = text[m[1]:end]
	}
	for section, required := range known {
		if _, ok := f.sections[section]; required && !ok {
			return f, &fixtureError{name, "must have a section named " + section}
		}
	}
	return f, nil
}

type fixtureError struct{ name, message string }

func (e *fixtureError) Error() string { return "the test file " + e.name + " " + e.message }

// loadFixtures reads every .test file under dir in the pinned Composer source, sorted by name.
func loadFixtures(t *testing.T, dir string, known map[string]bool) []fixture {
	t.Helper()
	files := testphp.SourceFiles(t, dir)
	names := make([]string, 0, len(files))
	for name := range files {
		if strings.HasSuffix(name, ".test") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	fixtures := make([]fixture, 0, len(names))
	for _, name := range names {
		f, err := parseFixture(name, files[name], known)
		if err != nil {
			t.Fatal(err)
		}
		fixtures = append(fixtures, f)
	}
	return fixtures
}

func TestParseFixtureSplitsSections(t *testing.T) {
	known := map[string]bool{"TEST": true, "RUN": true, "EXPECT": true, "LOCK": false}
	f, err := parseFixture("a.test", []byte("--TEST--\nTitle\n\n--RUN--\nupdate --lock\n--EXPECT--\nInstalling a/a (1.0.0)\n"), known)
	if err != nil {
		t.Fatal(err)
	}
	if got := []string{f.sections["TEST"], f.sections["RUN"], f.sections["EXPECT"]}; !slices.Equal(got, []string{"Title", "update --lock", "Installing a/a (1.0.0)\n"}) {
		t.Fatalf("sections = %q", got)
	}
	if _, err := parseFixture("b.test", []byte("--TEST--\nx\n--RUN--\nupdate\n"), known); err == nil {
		t.Fatal("a missing EXPECT section was accepted")
	}
	if _, err := parseFixture("c.test", []byte("--TEST--\nx\n--BOGUS--\ny\n"), known); err == nil {
		t.Fatal("an unknown section was accepted")
	}
}
