package exclude

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

type rule struct {
	pattern pattern
	negate  bool
}

// Filter is one source of exclude rules, like Composer's BaseExcludeFilter.
type Filter struct {
	rules []rule
}

// Exclude applies the rules in order to a path relative to the source, starting with a leading slash.
// The last matching rule decides, and with none the incoming verdict stands.
func (f *Filter) Exclude(relativePath string, exclude bool) bool {
	for _, r := range f.rules {
		if r.pattern.match(relativePath) {
			exclude = !r.negate
		}
	}
	return exclude
}

// add compiles a gitignore-style rule as BaseExcludeFilter::generatePattern does. A rule PCRE would reject
// is dropped, as Composer ignores patterns that fail to match.
func (f *Filter) add(text string) {
	negate := strings.HasPrefix(text, "!")
	text = strings.TrimLeft(text, "!")
	prefix := ""
	switch slash := strings.IndexByte(text, '/'); {
	case slash == 0:
		prefix = "^/"
	case slash < 0 || slash == len(text)-1:
		prefix = "/"
	}
	body := prefix + globToRegex(strings.Trim(text, "/")) + "(?=$|/)"
	if !closedByDelimiter(body) {
		return
	}
	compiled, err := compile(body)
	if err != nil {
		return
	}
	f.rules = append(f.rules, rule{pattern: compiled, negate: negate})
}

// closedByDelimiter reports whether PHP finds the pattern's closing } delimiter only at its end. The
// body never holds an unescaped {, so any unescaped } closes the pattern early and PHP rejects it.
func closedByDelimiter(body string) bool {
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '\\':
			i++
		case '}':
			return false
		}
	}
	return true
}

// ComposerFilter holds composer.json's archive excludes, like ComposerExcludeFilter.
func ComposerFilter(rules []string) *Filter {
	filter := &Filter{}
	for _, rule := range rules {
		filter.add(rule)
	}
	return filter
}

// GitFilter reads the export-ignore attributes of source/.gitattributes, like GitExcludeFilter.
func GitFilter(source string) (*Filter, error) {
	filter := &Filter{}
	data, err := os.ReadFile(filepath.Join(source, ".gitattributes")) // #nosec G304 -- the package's own file.
	if errors.Is(err, fs.ErrNotExist) {
		return filter, nil
	}
	if err != nil {
		return nil, err
	}
	for _, line := range bytes.SplitAfter(data, []byte("\n")) {
		text := strings.Trim(string(line), phpjson.TrimSet)
		if text == "" || text == "0" || strings.HasPrefix(text, "#") {
			continue
		}
		parts := splitSpace(text)
		if len(parts) != 2 {
			continue
		}
		switch parts[1] {
		case "export-ignore":
			filter.add(parts[0])
		case "-export-ignore":
			filter.add("!" + parts[0])
		}
	}
	return filter, nil
}

// splitSpace splits on runs of PCRE's \s, keeping empty edge fields as preg_split does.
func splitSpace(s string) []string {
	var parts []string
	start := 0
	for i := 0; i < len(s); i++ {
		if !isSpace(s[i]) {
			continue
		}
		parts = append(parts, s[start:i])
		for i+1 < len(s) && isSpace(s[i+1]) {
			i++
		}
		start = i + 1
	}
	return append(parts, s[start:])
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\v' || c == '\f' || c == '\r'
}
