package exclude

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

type rule struct {
	pattern pattern
	negate  bool
}

// Filter is one source of exclude rules, like Composer's BaseExcludeFilter.
type Filter struct {
	rules []rule
	// excludedDirs caches GitFilter's verdict on each directory; nil for other filters, which do not
	// prune.
	excludedDirs map[string]bool
}

// Exclude applies the rules in order to a path relative to the source, starting with a leading slash.
// The last matching rule decides, and with none the incoming verdict stands. Like git archive, GitFilter
// skips an export-ignored directory without looking inside, so no later rule brings a path below it back.
func (f *Filter) Exclude(relativePath string, exclude bool) bool {
	if f.excludedDirs != nil {
		if slash := strings.LastIndexByte(relativePath, '/'); slash > 0 && f.excludedDir(relativePath[:slash]) {
			return true
		}
	}
	return f.match(relativePath, exclude)
}

func (f *Filter) match(relativePath string, exclude bool) bool {
	for _, r := range f.rules {
		if r.pattern.match(relativePath) {
			exclude = !r.negate
		}
	}
	return exclude
}

func (f *Filter) excludedDir(dir string) bool {
	excluded, ok := f.excludedDirs[dir]
	if !ok {
		slash := strings.LastIndexByte(dir, '/')
		excluded = slash > 0 && f.excludedDir(dir[:slash]) || f.match(dir, false)
		f.excludedDirs[dir] = excluded
	}
	return excluded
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
	filter := &Filter{excludedDirs: map[string]bool{}}
	data, err := os.ReadFile(filepath.Join(source, ".gitattributes")) // #nosec G304 -- the package's own file.
	if errors.Is(err, fs.ErrNotExist) {
		return filter, nil
	}
	if err != nil {
		return nil, err
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	// Macros apply to every line, wherever they are defined.
	macros := map[string][]attribute{}
	for _, line := range lines {
		if path, attributes, ok := parseAttributesLine(strings.Trim(string(line), phpjson.TrimSet)); ok {
			if name, ok := strings.CutPrefix(path, "[attr]"); ok && isAttributeName(name) {
				macros[name] = attributes
			}
		}
	}
	for _, line := range lines {
		text := strings.Trim(string(line), phpjson.TrimSet)
		if text == "" || text == "0" || strings.HasPrefix(text, "#") {
			continue
		}
		path, attributes, ok := parseAttributesLine(text)
		if !ok || path[0] == '!' || len(path) > len("[attr]") && strings.HasPrefix(path, "[attr]") {
			continue
		}
		switch resolveExportIgnore(attributes, macros, nil) {
		case exportIgnored:
			filter.add(path)
		case exportKept:
			filter.add("!" + path)
		}
	}
	return filter, nil
}

// attribute is one attribute a .gitattributes line names, and whether the line sets it, as opposed to
// unsetting it (-name), leaving it unspecified (!name) or giving it a value (name=value).
type attribute struct {
	name string
	set  bool
}

// quotedPath matches a line that starts with a C-quoted path, which ends at its closing quote.
var quotedPath = lazyregexp.New(`^"((?:[^"\\]|\\(?:[abfnrtv"\\]|[0-3][0-7]{2}))*)"(.*)$`)

// parseAttributesLine is GitExcludeFilter::parseLine: a line's path and attributes, or false when it has
// no path or an attribute that is not well formed.
func parseAttributesLine(line string) (string, []attribute, bool) {
	var path, list string
	if m := quotedPath.FindStringSubmatch(line); m != nil {
		path, list = unquoteC(m[1]), m[2]
	} else {
		path, list = cutSpace(line)
	}
	if path == "" {
		return "", nil, false
	}
	var attributes []attribute
	for _, field := range splitSpace(list) {
		if field == "" {
			continue
		}
		state := ""
		if field[0] == '!' || field[0] == '-' {
			state, field = field[:1], field[1:]
		}
		name, _, valued := strings.Cut(field, "=")
		if !isAttributeName(name) {
			return "", nil, false
		}
		attributes = append(attributes, attribute{name: name, set: state == "" && !valued})
	}
	return path, attributes, true
}

// cutSpace is preg_split('#\s+#', $line, 2): line split around its first run of whitespace.
func cutSpace(line string) (string, string) {
	start := 0
	for start < len(line) && !isSpace(line[start]) {
		start++
	}
	end := start
	for end < len(line) && isSpace(line[end]) {
		end++
	}
	return line[:start], line[end:]
}

// isAttributeName matches Git's attribute names: letters, digits, "_", "." and "-", not starting with
// "-", and not reserved with the builtin_ prefix.
func isAttributeName(name string) bool {
	if name == "" || name[0] == '-' || strings.HasPrefix(name, "builtin_") {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		allowed := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-'
		if !allowed {
			return false
		}
	}
	return true
}

// unquoteC is stripcslashes on the escapes quotedPath allows.
func unquoteC(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch c := s[i]; c {
		case 'a':
			b.WriteByte('\a')
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'v':
			b.WriteByte('\v')
		case '0', '1', '2', '3':
			b.WriteByte((c-'0')<<6 | (s[i+1]-'0')<<3 | (s[i+2] - '0'))
			i += 2
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

type exportIgnore int

const (
	exportUnspecified exportIgnore = iota
	exportIgnored
	exportKept
)

// resolveExportIgnore applies attributes in order, expanding the macros they set in place.
func resolveExportIgnore(attributes []attribute, macros map[string][]attribute, expanding []string) exportIgnore {
	result := exportUnspecified
	for _, a := range attributes {
		switch {
		case a.name == "export-ignore":
			result = exportKept
			if a.set {
				result = exportIgnored
			}
		case a.set && macros[a.name] != nil && !slices.Contains(expanding, a.name):
			if expanded := resolveExportIgnore(macros[a.name], macros, append(slices.Clone(expanding), a.name)); expanded != exportUnspecified {
				result = expanded
			}
		}
	}
	return result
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
