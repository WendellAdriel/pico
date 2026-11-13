package classmap

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
)

// FindClasses is PhpFileParser::findClasses: the classes, interfaces, traits and enums the file declares.
func FindClasses(path string) ([]string, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- a file the autoload configuration names.
	if err != nil {
		message := "File at \"%s\" is not readable, check its permissions"
		if errors.Is(err, fs.ErrNotExist) {
			message = "File at \"%s\" does not exist, check your classmap definitions"
		}
		return nil, fmt.Errorf(message+"\nThe following message may be helpful:\nphp_strip_whitespace(%s): Failed to open stream: %s",
			path, path, fsutil.StreamError(err))
	}
	return Classes(string(data)), nil
}

// Classes finds the declarations in PHP source. Like class-map-generator 1.9, it reads the source as it
// is, unless a backtick could hide code from the cleaner, in which case it strips the source first.
func Classes(source string) []string {
	contents, raw := source, true
	if source == "" || strings.Contains(source, "`") {
		contents, raw = stripWhitespace(source), false
	}
	count := countDeclarationKeywords(contents)
	if count == 0 {
		return nil
	}
	contents = (&cleaner{contents: contents, maxMatches: count, raw: raw}).clean()
	var classes []string
	namespace := ""
	for i := 0; i < len(contents); {
		if !keywordBoundary(contents, i) {
			i++
			continue
		}
		if keyword, name, end := declaration(contents, i); end > 0 {
			i = end
			if name == "extends" || name == "implements" {
				continue
			}
			if name[0] == ':' {
				name = "xhp" + strings.NewReplacer("-", "_", ":", "__").Replace(name)[1:]
			} else if strings.EqualFold(keyword, "enum") {
				if colon := strings.LastIndexByte(name, ':'); colon >= 0 {
					name = name[:colon]
				}
			}
			classes = append(classes, strings.TrimLeft(namespace+name, `\`))
			continue
		}
		if ns, end := namespaceDeclaration(contents, i); end > 0 {
			i = end
			namespace = strings.NewReplacer(" ", "", "\t", "", "\r", "", "\n", "").Replace(ns) + `\`
			continue
		}
		i++
	}
	return classes
}

// countDeclarationKeywords counts the matches of {\b(?:class|interface|trait|enum)\s}i.
func countDeclarationKeywords(s string) int {
	count := 0
	for i := 0; i < len(s); {
		if i > 0 && isWordByte(s[i-1]) || !isWordByte(s[i]) {
			i++
			continue
		}
		matched := false
		for _, keyword := range typeKeywords {
			end := i + len(keyword)
			if end < len(s) && strings.EqualFold(s[i:end], keyword) && isPCRESpace(s[end]) {
				count++
				i = end + 1
				matched = true
				break
			}
		}
		if !matched {
			i++
		}
	}
	return count
}

// keywordBoundary is \b(?<![\\$:>]) before a word character at i.
func keywordBoundary(s string, i int) bool {
	if !isWordByte(s[i]) {
		return false
	}
	return i == 0 || !isWordByte(s[i-1]) && strings.IndexByte(`\$:>`, s[i-1]) < 0
}

// declaration matches (class|interface|trait|enum)\s++(name) at i, case-insensitively.
func declaration(s string, i int) (keyword, name string, end int) {
	for _, k := range typeKeywords {
		j := i + len(k)
		if j > len(s) || !strings.EqualFold(s[i:j], k) {
			continue
		}
		spaces := j
		for spaces < len(s) && isPCRESpace(s[spaces]) {
			spaces++
		}
		if spaces == j || spaces >= len(s) || !isNameStart(s[spaces]) {
			return "", "", 0
		}
		nameEnd := spaces + 1
		for nameEnd < len(s) && isNameChar(s[nameEnd]) {
			nameEnd++
		}
		return s[i:j], s[spaces:nameEnd], nameEnd
	}
	return "", "", 0
}

// namespaceDeclaration matches namespace(\s++label(\s*+\\\s*+label)*+)?\s*+[{;] at i, case-insensitively,
// giving back the optional group when only its absence lets the rest match.
func namespaceDeclaration(s string, i int) (name string, end int) {
	j := i + len("namespace")
	if j > len(s) || !strings.EqualFold(s[i:j], "namespace") {
		return "", 0
	}
	if groupEnd := namespaceName(s, j); groupEnd > j {
		if k := skipSpaces(s, groupEnd); k < len(s) && (s[k] == '{' || s[k] == ';') {
			return s[j:groupEnd], k + 1
		}
	}
	if k := skipSpaces(s, j); k < len(s) && (s[k] == '{' || s[k] == ';') {
		return "", k + 1
	}
	return "", 0
}

// namespaceName matches \s++label(\s*+\\\s*+label)*+ at j, or returns j.
func namespaceName(s string, j int) int {
	k := skipSpaces(s, j)
	if k == j || k >= len(s) || !isNamespaceStart(s[k]) {
		return j
	}
	k = label(s, k)
	for {
		m := skipSpaces(s, k)
		if m >= len(s) || s[m] != '\\' {
			return k
		}
		m = skipSpaces(s, m+1)
		if m >= len(s) || !isNamespaceStart(s[m]) {
			return k
		}
		k = label(s, m)
	}
}

func skipSpaces(s string, i int) int {
	for i < len(s) && isPCRESpace(s[i]) {
		i++
	}
	return i
}

func label(s string, i int) int {
	i++
	for i < len(s) && (isNamespaceStart(s[i]) || s[i] >= '0' && s[i] <= '9') {
		i++
	}
	return i
}

// isNamespaceStart is [a-zA-Z_\x7f-\xff].
func isNamespaceStart(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c >= 0x7f
}
