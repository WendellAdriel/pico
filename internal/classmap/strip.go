// Package classmap finds the classes a PHP file declares the way Composer's class-map-generator does:
// php_strip_whitespace, then PhpFileCleaner, then the class and namespace pattern. It also scans
// directories into class maps for the autoloader.
package classmap

import "strings"

type tokenKind int

const (
	tokOther tokenKind = iota
	tokWhitespace
	tokComment
	tokEndHeredoc
	tokEOF
)

type token struct {
	kind tokenKind
	text string
}

type lexState int

const (
	stInitial lexState = iota
	stScripting
	stDoubleQuotes
	stBackquote
	stHeredoc
	stNowdoc
	stEndHeredoc
)

// frame is one entry of the lexer's state stack. Scripting entered from a string with {$ or ${ ends at
// the brace that closes it.
type frame struct {
	state lexState
	label string
	depth int
}

// lexer is the part of PHP 8's scanner that php_strip_whitespace needs: where inline HTML, strings,
// heredocs, comments and whitespace start and end. Short open tags are off, as php.ini files set them.
type lexer struct {
	src   string
	pos   int
	stack []frame
}

// newLexer starts in inline HTML. Like php_strip_whitespace, it skips a #! line that ends in a newline.
func newLexer(src string) *lexer {
	l := &lexer{src: src, stack: []frame{{state: stInitial}}}
	if strings.HasPrefix(src, "#!") {
		if end := strings.IndexAny(src, "\r\n"); end >= 0 {
			l.pos = end + 1
			if strings.HasPrefix(src[end:], "\r\n") {
				l.pos++
			}
		}
	}
	return l
}

func (l *lexer) top() *frame { return &l.stack[len(l.stack)-1] }

func (l *lexer) push(f frame) { l.stack = append(l.stack, f) }

func (l *lexer) pop() {
	if len(l.stack) > 1 {
		l.stack = l.stack[:len(l.stack)-1]
	}
}

func (l *lexer) emit(start int, kind tokenKind) token {
	return token{kind: kind, text: l.src[start:l.pos]}
}

func (l *lexer) next() token {
	if l.pos >= len(l.src) {
		return token{kind: tokEOF}
	}
	switch l.top().state {
	case stInitial:
		return l.inline()
	case stDoubleQuotes:
		return l.quoted('"')
	case stBackquote:
		return l.quoted('`')
	case stHeredoc, stNowdoc:
		return l.heredocBody()
	case stEndHeredoc:
		f := l.top()
		start := l.pos
		for l.pos < len(l.src) && (l.src[l.pos] == ' ' || l.src[l.pos] == '\t') {
			l.pos++
		}
		l.pos += len(f.label)
		l.pop()
		return l.emit(start, tokEndHeredoc)
	}
	return l.scripting()
}

// inline is T_INLINE_HTML up to an open tag, or the open tag itself.
func (l *lexer) inline() token {
	start := l.pos
	if n := l.openTag(l.pos); n > 0 {
		l.pos += n
		l.top().state = stScripting
		return l.emit(start, tokOther)
	}
	for l.pos < len(l.src) {
		i := strings.Index(l.src[l.pos:], "<?")
		if i < 0 {
			l.pos = len(l.src)
			break
		}
		l.pos += i
		if l.openTag(l.pos) > 0 {
			break
		}
		l.pos += 2
	}
	return l.emit(start, tokOther)
}

// openTag returns the length of the open tag at i: <?= always, <?php only before whitespace or the end.
func (l *lexer) openTag(i int) int {
	rest := l.src[i:]
	if strings.HasPrefix(rest, "<?=") {
		return 3
	}
	if len(rest) < 5 || !strings.EqualFold(rest[:5], "<?php") {
		return 0
	}
	switch {
	case len(rest) == 5:
		return 5
	case strings.HasPrefix(rest[5:], "\r\n"):
		return 7
	case rest[5] == ' ' || rest[5] == '\t' || rest[5] == '\n' || rest[5] == '\r':
		return 6
	}
	return 0
}

var operators = []string{
	"<<=", ">>=", "**=", "...", "<=>", "===", "!==", "??=", "?->",
	"->", "=>", "::", "++", "--", "==", "!=", "<>", "<=", ">=", "+=", "-=", "*=", "/=", ".=", "%=", "&=", "|=", "^=",
	"<<", ">>", "&&", "||", "??", "**", "#[",
}

// operatorsByInitial is operators grouped by first byte, each group in the order above, so the longest
// operator still matches first.
var operatorsByInitial = func() (table [256][]string) {
	for _, op := range operators {
		table[op[0]] = append(table[op[0]], op)
	}
	return table
}()

var casts = []string{"integer", "int", "boolean", "bool", "float", "double", "real", "string", "binary", "array", "object", "unset", "void"}

func (l *lexer) scripting() token {
	start := l.pos
	c := l.src[l.pos]
	rest := l.src[l.pos:]
	switch {
	case isSpace(c):
		for l.pos < len(l.src) && isSpace(l.src[l.pos]) {
			l.pos++
		}
		return l.emit(start, tokWhitespace)
	case strings.HasPrefix(rest, "?>"):
		l.pos += 2
		if strings.HasPrefix(l.src[l.pos:], "\r\n") {
			l.pos += 2
		} else if l.pos < len(l.src) && (l.src[l.pos] == '\n' || l.src[l.pos] == '\r') {
			l.pos++
		}
		l.stack = l.stack[:1]
		l.stack[0].state = stInitial
		return l.emit(start, tokOther)
	case c == '#' && !strings.HasPrefix(rest, "#["), strings.HasPrefix(rest, "//"):
		for l.pos < len(l.src) && l.src[l.pos] != '\n' && l.src[l.pos] != '\r' && !strings.HasPrefix(l.src[l.pos:], "?>") {
			l.pos++
		}
		return l.emit(start, tokComment)
	case strings.HasPrefix(rest, "/*"):
		end := strings.Index(l.src[l.pos+2:], "*/")
		if end < 0 {
			l.pos = len(l.src)
		} else {
			l.pos += 2 + end + 2
		}
		return l.emit(start, tokComment)
	case c == '\'':
		l.pos++
		for l.pos < len(l.src) && l.src[l.pos] != '\'' {
			if l.src[l.pos] == '\\' {
				l.pos++
			}
			l.pos++
		}
		l.pos = min(l.pos+1, len(l.src))
		return l.emit(start, tokOther)
	case c == '"':
		l.pos++
		l.push(frame{state: stDoubleQuotes})
		return l.emit(start, tokOther)
	case c == '`':
		l.pos++
		l.push(frame{state: stBackquote})
		return l.emit(start, tokOther)
	case strings.HasPrefix(rest, "<<<"):
		if n, label, nowdoc := heredocStart(rest); n > 0 {
			l.pos += n
			state := stHeredoc
			if nowdoc {
				state = stNowdoc
			}
			l.push(frame{state: state, label: label})
			if l.closingLabelAt(l.pos, label) {
				l.top().state = stEndHeredoc
			}
			return l.emit(start, tokOther)
		}
	case c == '{':
		l.pos++
		l.top().depth++
		return l.emit(start, tokOther)
	case c == '}':
		l.pos++
		if f := l.top(); f.depth > 0 {
			f.depth--
			if f.depth == 0 && len(l.stack) > 1 {
				l.pop()
			}
		}
		return l.emit(start, tokOther)
	case c == '$' && l.pos+1 < len(l.src) && isLabelStart(l.src[l.pos+1]):
		l.pos++
		l.label()
		return l.emit(start, tokOther)
	case c == '(':
		if n := castLength(rest); n > 0 {
			l.pos += n
			return l.emit(start, tokOther)
		}
	case isLabelStart(c) || c == '\\':
		l.name()
		word := l.src[start:l.pos]
		if strings.EqualFold(word, "yield") {
			l.yieldFrom()
		}
		return l.emit(start, tokOther)
	case c >= '0' && c <= '9' || c == '.' && l.pos+1 < len(l.src) && l.src[l.pos+1] >= '0' && l.src[l.pos+1] <= '9':
		l.number()
		return l.emit(start, tokOther)
	}
	for _, op := range operatorsByInitial[c] {
		if strings.HasPrefix(rest, op) {
			l.pos += len(op)
			return l.emit(start, tokOther)
		}
	}
	l.pos++
	return l.emit(start, tokOther)
}

func (l *lexer) label() {
	for l.pos < len(l.src) && isLabelChar(l.src[l.pos]) {
		l.pos++
	}
}

// name reads an identifier or a namespaced name, one token since PHP 8. A lone backslash is its own token.
func (l *lexer) name() {
	if l.src[l.pos] == '\\' {
		l.pos++
		if l.pos >= len(l.src) || !isLabelStart(l.src[l.pos]) {
			return
		}
	}
	l.label()
	for l.pos+1 < len(l.src) && l.src[l.pos] == '\\' && isLabelStart(l.src[l.pos+1]) {
		l.pos++
		l.label()
	}
}

// yieldFrom extends "yield" to T_YIELD_FROM, which keeps the whitespace inside it.
func (l *lexer) yieldFrom() {
	i := l.pos
	for i < len(l.src) && isSpace(l.src[i]) {
		i++
	}
	if i == l.pos || len(l.src)-i < 4 || !strings.EqualFold(l.src[i:i+4], "from") || i+4 < len(l.src) && isLabelChar(l.src[i+4]) {
		return
	}
	l.pos = i + 4
}

func (l *lexer) number() {
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		switch {
		case c >= '0' && c <= '9', c == '_', c == '.', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
			l.pos++
		case (c == '+' || c == '-') && (l.src[l.pos-1] == 'e' || l.src[l.pos-1] == 'E'):
			l.pos++
		default:
			return
		}
	}
}

func castLength(rest string) int {
	i := 1
	for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t') {
		i++
	}
	for _, cast := range casts {
		if len(rest)-i < len(cast) || !strings.EqualFold(rest[i:i+len(cast)], cast) {
			continue
		}
		j := i + len(cast)
		for j < len(rest) && (rest[j] == ' ' || rest[j] == '\t') {
			j++
		}
		if j < len(rest) && rest[j] == ')' {
			return j + 1
		}
	}
	return 0
}

// heredocStart matches <<<[ \t]*(LABEL|'LABEL'|"LABEL") followed by a newline.
func heredocStart(rest string) (n int, label string, nowdoc bool) {
	i := 3
	for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t') {
		i++
	}
	quote := byte(0)
	if i < len(rest) && (rest[i] == '\'' || rest[i] == '"') {
		quote = rest[i]
		i++
	}
	if i >= len(rest) || !isLabelStart(rest[i]) {
		return 0, "", false
	}
	j := i
	for j < len(rest) && isLabelChar(rest[j]) {
		j++
	}
	label = rest[i:j]
	if quote != 0 {
		if j >= len(rest) || rest[j] != quote {
			return 0, "", false
		}
		j++
	}
	switch {
	case strings.HasPrefix(rest[j:], "\r\n"):
		j += 2
	case j < len(rest) && (rest[j] == '\n' || rest[j] == '\r'):
		j++
	default:
		return 0, "", false
	}
	return j, label, quote == '\''
}

// closingLabelAt reports a heredoc's closing label at the start of the line at i, after optional
// indentation. Like PHP, the label must be followed by something that cannot continue it.
func (l *lexer) closingLabelAt(i int, label string) bool {
	for i < len(l.src) && (l.src[i] == ' ' || l.src[i] == '\t') {
		i++
	}
	if i >= len(l.src) || !isLabelStart(l.src[i]) || len(label) >= len(l.src)-i || l.src[i:i+len(label)] != label {
		return false
	}
	return !isLabelChar(l.src[i+len(label)])
}

// quoted scans a double-quoted or backquoted string up to its end or an interpolated expression.
func (l *lexer) quoted(delimiter byte) token {
	start := l.pos
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		switch {
		case c == delimiter:
			if l.pos > start {
				return l.emit(start, tokOther)
			}
			l.pos++
			l.pop()
			return l.emit(start, tokOther)
		case c == '\\':
			l.pos += 2
			continue
		case l.interpolation():
			if l.pos > start {
				return l.emit(start, tokOther)
			}
			return l.enterInterpolation()
		}
		l.pos++
	}
	l.pos = min(l.pos, len(l.src))
	return l.emit(start, tokOther)
}

// interpolation reports {$ or ${ at the current position, where embedded code starts.
func (l *lexer) interpolation() bool {
	rest := l.src[l.pos:]
	return strings.HasPrefix(rest, "{$") || strings.HasPrefix(rest, "${")
}

func (l *lexer) enterInterpolation() token {
	start := l.pos
	l.pos += 2
	if l.src[start] == '{' {
		l.pos--
	}
	l.push(frame{state: stScripting, depth: 1})
	return l.emit(start, tokOther)
}

func (l *lexer) heredocBody() token {
	f := l.top()
	nowdoc := f.state == stNowdoc
	start := l.pos
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		switch {
		case c == '\r' || c == '\n':
			l.pos++
			if c == '\r' && l.pos < len(l.src) && l.src[l.pos] == '\n' {
				l.pos++
			}
			if l.closingLabelAt(l.pos, f.label) {
				f.state = stEndHeredoc
				return l.emit(start, tokOther)
			}
			continue
		case nowdoc:
		case c == '\\':
			if l.pos+1 < len(l.src) && l.src[l.pos+1] != '\n' && l.src[l.pos+1] != '\r' {
				l.pos++
			}
		case l.interpolation():
			if l.pos > start {
				return l.emit(start, tokOther)
			}
			return l.enterInterpolation()
		}
		l.pos++
	}
	l.pos = min(l.pos, len(l.src))
	return l.emit(start, tokOther)
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

func isLabelStart(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c >= 0x80
}

func isLabelChar(c byte) bool { return isLabelStart(c) || c >= '0' && c <= '9' }

// stripWhitespace is php_strip_whitespace: comments go, each run of whitespace becomes one space, and the
// token after a heredoc's closing label is followed by a newline.
func stripWhitespace(src string) string {
	l := newLexer(src)
	var out strings.Builder
	out.Grow(len(src))
	prevSpace := false
	for {
		t := l.next()
		switch t.kind {
		case tokEOF:
			return out.String()
		case tokWhitespace:
			if !prevSpace {
				out.WriteByte(' ')
				prevSpace = true
			}
			continue
		case tokComment:
			continue
		case tokEndHeredoc:
			out.WriteString(t.text)
			if after := l.next(); after.kind != tokWhitespace {
				out.WriteString(after.text)
			}
			out.WriteByte('\n')
			prevSpace = true
			continue
		}
		out.WriteString(t.text)
		prevSpace = false
	}
}
