// Package jsonlint reports JSON syntax errors with the messages of seld/jsonlint 1.x, which Composer
// prints when composer.json or auth.json cannot be parsed.
package jsonlint

import (
	"strconv"
	"strings"
)

// Lexer tokens, numbered as in seld/jsonlint.
const (
	tokEOF        = 1
	tokInvalid    = -1
	tokSkip       = 0
	tokError      = 2
	tokBreakLine  = 3
	tokComment    = 30
	tokOpenComm   = 31
	tokCloseComm  = 32
	tokString     = 4
	tokNumber     = 6
	tokNull       = 8
	tokTrue       = 10
	tokFalse      = 11
	tokEnd        = 14
	tokOpenBrace  = 17
	tokCloseBrace = 18
	tokColon      = 21
	tokComma      = 22
	tokOpenBrack  = 23
	tokCloseBrack = 24
)

type location struct {
	firstLine, lastLine, firstColumn, lastColumn int
}

// lexer is seld/jsonlint's Lexer, matching its rules byte by byte as PCRE does without the u modifier.
type lexer struct {
	input    string
	more     bool
	done     bool
	offset   int
	match    string
	yytext   string
	yylineno int
	yyleng   int
	yylloc   location
}

func newLexer(input string) *lexer {
	return &lexer{input: input, yylloc: location{firstLine: 1, lastLine: 1}}
}

// lex returns the next token, skipping whitespace and rejecting comments.
func (l *lexer) lex() (int, error) {
	for {
		symbol := l.next()
		switch symbol {
		case tokSkip, tokBreakLine:
			continue
		case tokComment, tokOpenComm:
			return 0, &Error{Message: "Lexical error on line " + strconv.Itoa(l.yylineno+1) + ". Comments are not allowed.\n" + l.showPosition()}
		case tokCloseComm:
			return 0, &Error{Message: "Lexical error on line " + strconv.Itoa(l.yylineno+1) + ". Unexpected token.\n" + l.showPosition()}
		}
		return symbol, nil
	}
}

func (l *lexer) next() int {
	if l.done {
		return tokEOF
	}
	if l.offset == len(l.input) {
		l.done = true
	}
	if !l.more {
		l.yytext, l.match = "", ""
	}
	rest := l.input[l.offset:]
	for rule := range 18 {
		n, ok := matchRule(rule, rest, l.input, l.offset)
		if !ok {
			continue
		}
		matched := rest[:n]
		lines := strings.Split(matched, "\n")[1:]
		l.yylineno += len(lines)
		lastColumn := l.yylloc.lastColumn + len(matched)
		if len(lines) > 0 {
			lastColumn = len(lines[len(lines)-1])
		}
		l.yylloc = location{firstLine: l.yylloc.lastLine, lastLine: l.yylineno + 1, firstColumn: l.yylloc.lastColumn, lastColumn: lastColumn}
		l.yytext += matched
		l.match += matched
		l.yyleng = len(l.yytext)
		l.more = false
		l.offset += n
		return l.action(rule)
	}
	return tokEOF
}

func (l *lexer) action(rule int) int {
	switch rule {
	case 0:
		return tokBreakLine
	case 1:
		return tokSkip
	case 2:
		return tokNumber
	case 3:
		l.yytext = l.yytext[1 : l.yyleng-1]
		return tokString
	case 4:
		return tokOpenBrace
	case 5:
		return tokCloseBrace
	case 6:
		return tokOpenBrack
	case 7:
		return tokCloseBrack
	case 8:
		return tokComma
	case 9:
		return tokColon
	case 10:
		return tokTrue
	case 11:
		return tokFalse
	case 12:
		return tokNull
	case 13:
		return tokEnd
	case 14:
		return tokComment
	case 15:
		return tokOpenComm
	case 16:
		return tokCloseComm
	}
	return tokInvalid
}

// matchRule reports the length of rule's match at the start of rest, as the anchored PCRE rules do.
func matchRule(rule int, rest, input string, offset int) (int, bool) {
	switch rule {
	case 0: // \s*\n\r?
		n := 0
		lastNewline := -1
		for n < len(rest) && isSpace(rest[n]) {
			if rest[n] == '\n' {
				lastNewline = n
			}
			n++
		}
		if lastNewline < 0 {
			return 0, false
		}
		end := lastNewline + 1
		if end < len(rest) && rest[end] == '\r' {
			end++
		}
		return end, true
	case 1: // \s+
		n := 0
		for n < len(rest) && isSpace(rest[n]) {
			n++
		}
		return n, n > 0
	case 2:
		return matchNumber(rest, input, offset)
	case 3:
		return matchString(rest)
	case 4:
		return 1, strings.HasPrefix(rest, "{")
	case 5:
		return 1, strings.HasPrefix(rest, "}")
	case 6:
		return 1, strings.HasPrefix(rest, "[")
	case 7:
		return 1, strings.HasPrefix(rest, "]")
	case 8:
		return 1, strings.HasPrefix(rest, ",")
	case 9:
		return 1, strings.HasPrefix(rest, ":")
	case 10:
		return matchWord(rest, "true")
	case 11:
		return matchWord(rest, "false")
	case 12:
		return matchWord(rest, "null")
	case 13: // $ also matches before a final newline
		return 0, rest == "" || rest == "\n"
	case 14:
		return 2, strings.HasPrefix(rest, "//")
	case 15:
		return 2, strings.HasPrefix(rest, "/*")
	case 16:
		return 2, strings.HasPrefix(rest, "*/")
	case 17: // . matches one byte that is not a newline
		return 1, rest != "" && rest[0] != '\n'
	}
	return 0, false
}

// isSpace is PCRE's \s without the u modifier.
func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\v' || c == '\f' || c == '\r'
}

func isWord(c byte) bool {
	return c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

// matchWord matches word followed by a word boundary.
func matchWord(rest, word string) (int, bool) {
	if !strings.HasPrefix(rest, word) || (len(rest) > len(word) && isWord(rest[len(word)])) {
		return 0, false
	}
	return len(word), true
}

// matchNumber matches -?([0-9]|[1-9][0-9]+)(\.[0-9]+)?([eE][+-]?[0-9]+)?\b with PCRE's backtracking.
func matchNumber(rest, input string, offset int) (int, bool) {
	start := 0
	if strings.HasPrefix(rest, "-") {
		start = 1
	}
	var integerEnds []int
	if start < len(rest) && isDigit(rest[start]) {
		// The first alternative is a single digit; the second, tried after it, is [1-9][0-9]+.
		integerEnds = append(integerEnds, start+1)
		if rest[start] != '0' {
			n := start + 1
			for n < len(rest) && isDigit(rest[n]) {
				n++
			}
			for end := n; end >= start+2; end-- {
				integerEnds = append(integerEnds, end)
			}
		}
	}
	for _, end := range integerEnds {
		for _, withFraction := range optionalEnds(rest, end, fractionEnd) {
			for _, withExponent := range optionalEnds(rest, withFraction, exponentEnd) {
				if boundary(input, offset+withExponent) {
					return withExponent, true
				}
			}
		}
	}
	return 0, false
}

// optionalEnds lists where an optional greedy group can end, longest first, then the empty match.
func optionalEnds(rest string, from int, group func(string, int) []int) []int {
	return append(group(rest, from), from)
}

func fractionEnd(rest string, from int) []int {
	if from >= len(rest) || rest[from] != '.' {
		return nil
	}
	n := from + 1
	for n < len(rest) && isDigit(rest[n]) {
		n++
	}
	var ends []int
	for end := n; end > from+1; end-- {
		ends = append(ends, end)
	}
	return ends
}

func exponentEnd(rest string, from int) []int {
	if from >= len(rest) || (rest[from] != 'e' && rest[from] != 'E') {
		return nil
	}
	digits := from + 1
	var ends []int
	for _, signed := range []bool{true, false} {
		d := digits
		if signed {
			if d >= len(rest) || (rest[d] != '+' && rest[d] != '-') {
				continue
			}
			d++
		}
		n := d
		for n < len(rest) && isDigit(rest[n]) {
			n++
		}
		for end := n; end > d; end-- {
			ends = append(ends, end)
		}
	}
	return ends
}

// boundary is \b at position i of input.
func boundary(input string, i int) bool {
	before := i > 0 && isWord(input[i-1])
	after := i < len(input) && isWord(input[i])
	return before != after
}

// matchString matches "(?>\\["bfnrt/\\]|\\u[a-fA-F0-9]{4}|[^\0-\x1f\\"]++)*+".
func matchString(rest string) (int, bool) {
	if !strings.HasPrefix(rest, `"`) {
		return 0, false
	}
	n := 1
	for n < len(rest) {
		c := rest[n]
		switch {
		case c == '"':
			return n + 1, true
		case c == '\\':
			if n+1 < len(rest) && strings.IndexByte(`"bfnrt/\`, rest[n+1]) >= 0 {
				n += 2
				continue
			}
			if n+6 <= len(rest) && rest[n+1] == 'u' && isHex(rest[n+2:n+6]) {
				n += 6
				continue
			}
			return 0, false
		case c < 0x20:
			return 0, false
		default:
			n++
		}
	}
	return 0, false
}

func isHex(s string) bool {
	if len(s) != 4 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !isDigit(c) && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

func (l *lexer) showPosition() string {
	if l.yylineno == 0 && l.offset == 1 && l.match != "{" {
		return l.match + "...\n^"
	}
	pre := strings.ReplaceAll(l.pastInput(), "\n", "")
	dashes := strings.Repeat("-", max(0, len(pre)-1))
	return pre + strings.ReplaceAll(l.upcomingInput(), "\n", "") + "\n" + dashes + "^"
}

func (l *lexer) pastInput() string {
	past := l.offset - len(l.match)
	prefix := ""
	if past > 20 {
		prefix = "..."
	}
	return prefix + substr(l.input, max(0, past-20), min(20, past))
}

func (l *lexer) upcomingInput() string {
	next := l.match
	if len(next) < 20 {
		next += substr(l.input, l.offset, 20-len(next))
	}
	suffix := ""
	if len(next) > 20 {
		suffix = "..."
	}
	return substr(next, 0, 20) + suffix
}

func (l *lexer) fullUpcomingInput() string {
	next := l.match
	if strings.HasPrefix(next, `"`) && strings.Count(next, `"`) == 1 {
		end := len(l.input)
		if end != l.offset {
			quote := indexFrom(l.input, `"`, l.offset+1)
			newline := indexFrom(l.input, "\n", l.offset+1)
			end = min(orLen(quote, len(l.input)), orLen(newline, len(l.input)))
		}
		next += substr(l.input, l.offset, end-l.offset)
	} else if len(next) < 20 {
		next += substr(l.input, l.offset, 20-len(next))
	}
	return next
}

// indexFrom is PHP's strpos with an offset, returning -1 when not found or when the offset is past the end.
func indexFrom(s, sep string, from int) int {
	if from > len(s) {
		return -1
	}
	i := strings.Index(s[from:], sep)
	if i < 0 {
		return -1
	}
	return from + i
}

// orLen follows PHP's `strpos(...) ?: $len`: not found and position 0 both fall back to the length.
func orLen(i, length int) int {
	if i <= 0 {
		return length
	}
	return i
}

// substr is PHP's substr for non-negative start and length.
func substr(s string, start, length int) string {
	if start >= len(s) || length <= 0 {
		return ""
	}
	return s[start:min(len(s), start+length)]
}
