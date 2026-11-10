package jsonfile

import "strings"

// The scanners below match the grammar of JsonManipulator::DEFINES. Its possessive quantifiers make every
// rule match one way only, so a greedy scan finds the same spans as the PCRE subroutines. Each returns the
// end of the match, or -1.

// isSpace is PCRE's \s without the u modifier.
func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\v' || c == '\f' || c == '\r'
}

// isSpaceRune is isSpace for a decoded character: only ASCII whitespace counts.
func isSpaceRune(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\v' || r == '\f' || r == '\r'
}

func skipSpace(s string, i int) int {
	for i < len(s) && isSpace(s[i]) {
		i++
	}
	return i
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

// scanString matches " (?:[^"\\]*+ | \\ ["\\bfnrt\/] | \\ u [0-9A-Fa-f]{4} )* ".
func scanString(s string, i int) int {
	if i >= len(s) || s[i] != '"' {
		return -1
	}
	for i++; i < len(s); {
		switch c := s[i]; {
		case c == '"':
			return i + 1
		case c != '\\':
			i++
		case i+1 < len(s) && strings.IndexByte(`"\bfnrt/`, s[i+1]) >= 0:
			i += 2
		case i+5 < len(s) && s[i+1] == 'u' && isHex4(s[i+2:i+6]):
			i += 6
		default:
			return -1
		}
	}
	return -1
}

func isHex4(s string) bool {
	for i := range len(s) {
		c := s[i]
		if !isDigit(c) && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// scanNumber matches -? (?= [1-9]|0(?!\d) ) \d++ (?:\.\d++)? (?:[eE] [+-]?+ \d++)?.
func scanNumber(s string, i int) int {
	if i < len(s) && s[i] == '-' {
		i++
	}
	if i >= len(s) || !isDigit(s[i]) || (s[i] == '0' && i+1 < len(s) && isDigit(s[i+1])) {
		return -1
	}
	i = skipDigits(s, i)
	if i+1 < len(s) && s[i] == '.' && isDigit(s[i+1]) {
		i = skipDigits(s, i+1)
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		j := i + 1
		if j < len(s) && (s[j] == '+' || s[j] == '-') {
			j++
		}
		if j < len(s) && isDigit(s[j]) {
			i = skipDigits(s, j)
		}
	}
	return i
}

func skipDigits(s string, i int) int {
	for i < len(s) && isDigit(s[i]) {
		i++
	}
	return i
}

// scanArray matches \[ (?: (?&json) \s*+ (?: , (?&json) \s*+ )*+ )?+ \s*+ \].
func scanArray(s string, i int) int {
	if i >= len(s) || s[i] != '[' {
		return -1
	}
	i++
	if end := scanJSON(s, i); end >= 0 {
		i = skipSpace(s, end)
		for i < len(s) && s[i] == ',' {
			end := scanJSON(s, i+1)
			if end < 0 {
				break
			}
			i = skipSpace(s, end)
		}
	}
	i = skipSpace(s, i)
	if i < len(s) && s[i] == ']' {
		return i + 1
	}
	return -1
}

// scanPair matches \s*+ (?&string) \s*+ : (?&json) \s*+.
func scanPair(s string, i int) int {
	i = scanString(s, skipSpace(s, i))
	if i < 0 {
		return -1
	}
	i = skipSpace(s, i)
	if i >= len(s) || s[i] != ':' {
		return -1
	}
	i = scanJSON(s, i+1)
	if i < 0 {
		return -1
	}
	return skipSpace(s, i)
}

// scanObject matches \{ (?: (?&pair) (?: , (?&pair) )*+ )?+ \s*+ \}.
func scanObject(s string, i int) int {
	if i >= len(s) || s[i] != '{' {
		return -1
	}
	i++
	if end := scanPair(s, i); end >= 0 {
		i = end
		for i < len(s) && s[i] == ',' {
			end := scanPair(s, i+1)
			if end < 0 {
				break
			}
			i = end
		}
	}
	i = skipSpace(s, i)
	if i < len(s) && s[i] == '}' {
		return i + 1
	}
	return -1
}

// scanJSON matches \s*+ (?: number | boolean | string | array | object ).
func scanJSON(s string, i int) int {
	i = skipSpace(s, i)
	if i >= len(s) {
		return -1
	}
	switch c := s[i]; {
	case c == '-' || isDigit(c):
		return scanNumber(s, i)
	case c == '"':
		return scanString(s, i)
	case c == '[':
		return scanArray(s, i)
	case c == '{':
		return scanObject(s, i)
	}
	for _, word := range []string{"true", "false", "null"} {
		if strings.HasPrefix(s[i:], word) {
			return i + len(word)
		}
	}
	return -1
}

// keyPattern matches a key as the manipulator's regexes do: the JSON-encoded name as literal text,
// optionally with case folding and an optional backslash before each slash.
type keyPattern struct {
	text           string
	foldCase       bool
	escapedSlashes bool
}

// match reports where the pattern ends when it matches at i, or -1.
func (k keyPattern) match(s string, i int) int {
	for j := 0; j < len(k.text); j++ {
		c := k.text[j]
		if c == '/' && k.escapedSlashes && i < len(s) && s[i] == '\\' {
			i++
		}
		if i >= len(s) || (s[i] != c && (!k.foldCase || lower(s[i]) != lower(c))) {
			return -1
		}
		i++
	}
	return i
}

func lower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

// xLiteral is the pattern of preg_quote(JsonFile::encode(key)) inside an x-mode regex, which drops spaces.
func xLiteral(key any) keyPattern {
	return keyPattern{text: strings.ReplaceAll(EncodeValue(key), " ", "")}
}

// memberSpan is a match of ^\s*\{\s*(?:(?&string)\s*:\s*(?&json)\s*,\s*)*? followed by a key: start is
// where the key begins.
type memberSpan struct {
	start int
}

// findMember walks the members of the object that starts after leading whitespace at open, trying the lazy
// loop's iterations in order, and returns the first member position where try matches.
func findMember(s string, open int, try func(pos int) bool) (memberSpan, bool) {
	i := skipSpace(s, open)
	if i >= len(s) || s[i] != '{' {
		return memberSpan{}, false
	}
	i = skipSpace(s, i+1)
	for {
		if try(i) {
			return memberSpan{start: i}, true
		}
		end := scanString(s, i)
		if end < 0 {
			return memberSpan{}, false
		}
		end = skipSpace(s, end)
		if end >= len(s) || s[end] != ':' {
			return memberSpan{}, false
		}
		end = scanJSON(s, end+1)
		if end < 0 {
			return memberSpan{}, false
		}
		end = skipSpace(s, end)
		if end >= len(s) || s[end] != ',' {
			return memberSpan{}, false
		}
		i = skipSpace(s, end+1)
	}
}

// keyValue matches KEY \s*:\s* at i and returns where the value starts, or -1.
func keyValue(s string, i int, key keyPattern) int {
	i = key.match(s, i)
	if i < 0 {
		return -1
	}
	i = skipSpace(s, i)
	if i >= len(s) || s[i] != ':' {
		return -1
	}
	return skipSpace(s, i+1)
}

// mainNode is the match of the manipulator's node regex: the top-level member key, with content scanned
// by scan.
type mainNode struct {
	start, contentStart, contentEnd int
}

func findMainNode(s string, key keyPattern, scan func(string, int) int) (mainNode, bool) {
	var node mainNode
	_, ok := findMember(s, 0, func(pos int) bool {
		value := keyValue(s, pos, key)
		if value < 0 {
			return false
		}
		end := scan(s, value)
		if end < 0 {
			return false
		}
		node = mainNode{start: pos, contentStart: value, contentEnd: end}
		return true
	})
	return node, ok
}

// braces splits a {...} or [...] text as #^\{(?P<leadingspace>\s*?)(?P<content>\S+.*?)?(?P<trailingspace>\s*)\}$#s
// does: an inner text of only whitespace has no content and all of it as trailing space.
func braces(text string) (leading, content, trailing string, hasContent bool) {
	inner := text[1 : len(text)-1]
	trimmedLeft := strings.TrimLeftFunc(inner, isSpaceRune)
	if trimmedLeft == "" {
		return "", "", inner, false
	}
	trimmed := strings.TrimRightFunc(trimmedLeft, isSpaceRune)
	return inner[:len(inner)-len(trimmedLeft)], trimmed, trimmedLeft[len(trimmed):], true
}
