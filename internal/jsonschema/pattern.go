package jsonschema

import (
	"regexp"
	"strings"
	"sync"
)

var (
	patternsMu sync.Mutex
	patterns   = map[string]func(string) bool{}
)

// compilePattern returns a matcher for a schema pattern as preg_match runs it with the u modifier that the
// library adds: \d and \s follow Unicode properties and $ also matches before a final newline.
func compilePattern(pattern string) func(string) bool {
	patternsMu.Lock()
	defer patternsMu.Unlock()
	if match, ok := patterns[pattern]; ok {
		return match
	}
	match := lookaheadPattern(pattern)
	if match == nil {
		re, err := regexp.Compile(translatePattern(pattern))
		if err != nil {
			match = func(string) bool { return false }
		} else {
			match = re.MatchString
		}
	}
	patterns[pattern] = match
	return match
}

// lookaheadPattern covers the schema's one pattern with a lookahead, which Go's regexp cannot express.
func lookaheadPattern(pattern string) func(string) bool {
	if pattern != "^ignore(?!-unreachable$)" {
		return nil
	}
	return func(s string) bool {
		rest, ok := strings.CutPrefix(s, "ignore")
		return ok && rest != "-unreachable" && rest != "-unreachable\n"
	}
}

// translatePattern rewrites PCRE syntax whose meaning differs in Go's regexp.
func translatePattern(pattern string) string {
	var b strings.Builder
	inClass := false
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch {
		case c == '\\' && i+1 < len(pattern):
			i++
			switch pattern[i] {
			case 'd':
				b.WriteString(`\p{Nd}`)
			case 's':
				if inClass {
					b.WriteString(`\t\n\v\f\r\p{Z}`)
				} else {
					b.WriteString(`[\t\n\v\f\r\p{Z}]`)
				}
			default:
				b.WriteByte('\\')
				b.WriteByte(pattern[i])
			}
		case inClass:
			if c == ']' {
				inClass = false
			}
			b.WriteByte(c)
		case c == '[':
			inClass = true
			b.WriteByte(c)
			if strings.HasPrefix(pattern[i+1:], "^]") || strings.HasPrefix(pattern[i+1:], "]") {
				n := strings.IndexByte(pattern[i+1:], ']') + 1
				b.WriteString(pattern[i+1 : i+1+n])
				i += n
			}
		case c == '$':
			b.WriteString(`(?:\n?\z)`)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}
