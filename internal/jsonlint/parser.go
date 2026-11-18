package jsonlint

import (
	"errors"
	"html"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// Error is a ParsingException: Message is the text Composer prints after "does not contain valid JSON".
type Error struct {
	Message string
	// Line is the lexer's zero-based line for syntax errors and the one-based line for a duplicate key,
	// as seld/jsonlint reports them in its details.
	Line int
	// DuplicateKey is set when the error is a duplicate key.
	DuplicateKey string
}

func (e *Error) Error() string {
	return e.Message
}

// Flags select seld/jsonlint's parser options.
type Flags int

const (
	// DetectKeyConflicts fails on a key repeated in one object.
	DetectKeyConflicts Flags = 1
	// ParseToAssoc compares keys as PHP array keys, so "1" and "01" differ but "1" equals 1.
	ParseToAssoc Flags = 4
)

var terminals = map[int]string{2: "error", 4: "STRING", 6: "NUMBER", 8: "NULL", 10: "TRUE", 11: "FALSE", 14: "EOF",
	17: "{", 18: "}", 21: ":", 22: ",", 23: "[", 24: "]"}

// productions maps a rule to its left-hand symbol and length.
var productions = map[int][2]int{1: {3, 1}, 2: {5, 1}, 3: {7, 1}, 4: {9, 1}, 5: {9, 1}, 6: {12, 2}, 7: {13, 1},
	8: {13, 1}, 9: {13, 1}, 10: {13, 1}, 11: {13, 1}, 12: {13, 1}, 13: {15, 2}, 14: {15, 3}, 15: {20, 3},
	16: {19, 1}, 17: {19, 3}, 18: {16, 2}, 19: {16, 3}, 20: {25, 1}, 21: {25, 3}}

type actionKind int

const (
	actGoto actionKind = iota
	actShift
	actReduce
	actAccept
)

type entry struct {
	symbol int
	kind   actionKind
	target int
}

func g(symbol, state int) entry  { return entry{symbol, actGoto, state} }
func sh(symbol, state int) entry { return entry{symbol, actShift, state} }
func red(symbol, rule int) entry { return entry{symbol, actReduce, rule} }
func reds(rule int, symbols ...int) []entry {
	out := make([]entry, len(symbols))
	for i, s := range symbols {
		out[i] = red(s, rule)
	}
	return out
}

var valueStart = []entry{g(3, 5), sh(4, 12), g(5, 6), sh(6, 13), g(7, 3), sh(8, 9), g(9, 4), sh(10, 10), sh(11, 11)}

func valueState(valueGoto int, extra ...entry) []entry {
	out := append([]entry{}, valueStart...)
	out = append(out, g(13, valueGoto), g(15, 7), g(16, 8), sh(17, 14), sh(23, 15))
	return append(out, extra...)
}

// table is seld/jsonlint's parse table; each state keeps its entries in the source's order, which sets the
// order of the "Expected" list in error messages.
var table = [][]entry{
	0:  {g(3, 5), sh(4, 12), g(5, 6), sh(6, 13), g(7, 3), sh(8, 9), g(9, 4), sh(10, 10), sh(11, 11), g(12, 1), g(13, 2), g(15, 7), g(16, 8), sh(17, 14), sh(23, 15)},
	1:  {{1, actAccept, 0}},
	2:  {sh(14, 16)},
	3:  reds(7, 14, 18, 22, 24),
	4:  reds(8, 14, 18, 22, 24),
	5:  reds(9, 14, 18, 22, 24),
	6:  reds(10, 14, 18, 22, 24),
	7:  reds(11, 14, 18, 22, 24),
	8:  reds(12, 14, 18, 22, 24),
	9:  reds(3, 14, 18, 22, 24),
	10: reds(4, 14, 18, 22, 24),
	11: reds(5, 14, 18, 22, 24),
	12: reds(1, 14, 18, 21, 22, 24),
	13: reds(2, 14, 18, 22, 24),
	14: {g(3, 20), sh(4, 12), sh(18, 17), g(19, 18), g(20, 19)},
	15: append(valueState(23), sh(24, 21), g(25, 22)),
	16: {red(1, 6)},
	17: reds(13, 14, 18, 22, 24),
	18: {sh(18, 24), sh(22, 25)},
	19: reds(16, 18, 22),
	20: {sh(21, 26)},
	21: reds(18, 14, 18, 22, 24),
	22: {sh(22, 28), sh(24, 27)},
	23: reds(20, 22, 24),
	24: reds(14, 14, 18, 22, 24),
	25: {g(3, 20), sh(4, 12), g(20, 29)},
	26: valueState(30),
	27: reds(19, 14, 18, 22, 24),
	28: valueState(31),
	29: reds(17, 18, 22),
	30: reds(15, 18, 22),
	31: reds(21, 22, 24),
}

func lookup(state, symbol int) (entry, bool) {
	for _, e := range table[state] {
		if e.symbol == symbol {
			return e, true
		}
	}
	return entry{}, false
}

// Values on the parser's value stack: decoded strings, members, and markers for everything else.
type (
	nullValue  struct{}
	otherValue struct{}
	member     struct {
		key    string
		isNull bool
	}
	memberSet struct {
		keys map[string]bool // key -> value is not null
	}
)

var (
	unescapedBackslash = lazyregexp.New(`".+?(\\[^"bfnrt/\\u](...)?)`)
	escapeSequence     = lazyregexp.New(`\\["bfnrt/\\]|\\u[a-fA-F0-9]{4}`)
)

// Lint returns the error seld/jsonlint reports for input, or nil when it parses.
func Lint(input string, flags Flags) *Error {
	if strings.HasPrefix(input, "\xEF\xBB\xBF") {
		return &Error{Message: "BOM detected, make sure your input does not include a Unicode Byte-Order-Mark"}
	}
	p := parser{lexer: newLexer(input), flags: flags}
	return p.parse()
}

type parser struct {
	lexer  *lexer
	flags  Flags
	stack  []int
	vstack []any
}

func (p *parser) parse() *Error {
	p.stack = []int{0}
	p.vstack = []any{nil}
	yylineno := 0
	yytext := ""
	symbol, haveSymbol := 0, false
	for {
		state := p.stack[len(p.stack)-1]
		var action entry
		var ok bool
		if state == 16 {
			action, ok = red(0, 6), true
		} else {
			if !haveSymbol {
				s, err := p.lexer.lex()
				if err != nil {
					var lintErr *Error
					errors.As(err, &lintErr)
					return lintErr
				}
				symbol, haveSymbol = s, true
			}
			action, ok = lookup(state, symbol)
			ok = ok && action.kind != actGoto
		}
		if !ok {
			return p.syntaxError(state, yylineno)
		}
		switch action.kind {
		case actShift:
			p.stack = append(p.stack, symbol, action.target)
			p.vstack = append(p.vstack, p.lexer.yytext)
			haveSymbol = false
			yytext = p.lexer.yytext
			yylineno = p.lexer.yylineno
		case actReduce:
			rule := action.target
			length := productions[rule][1]
			token, done, err := p.reduce(rule, length, yytext, yylineno)
			if err != nil {
				return err
			}
			if done {
				return nil
			}
			p.stack = p.stack[:len(p.stack)-2*length]
			p.vstack = p.vstack[:len(p.vstack)-length]
			lhs := productions[rule][0]
			p.stack = append(p.stack, lhs)
			p.vstack = append(p.vstack, token)
			next, _ := lookup(p.stack[len(p.stack)-2], lhs)
			p.stack = append(p.stack, next.target)
		case actAccept:
			return nil
		}
	}
}

func (p *parser) syntaxError(state, yylineno int) *Error {
	var expected []string
	for _, e := range table[state] {
		if name, ok := terminals[e.symbol]; ok && e.symbol > 2 {
			expected = append(expected, "'"+name+"'")
		}
	}
	l := p.lexer
	message := ""
	first := substr(l.match, 0, 1)
	if contains(expected, "'STRING'") && (first == `"` || first == "'") {
		message = "Invalid string"
		upcoming := l.fullUpcomingInput()
		if first == "'" {
			message += ", it appears you used single quotes instead of double quotes"
		} else if m := unescapedBackslash.FindStringSubmatch(upcoming); m != nil {
			message += ", it appears you have an unescaped backslash at: " + m[1]
		} else if strings.Contains(upcoming, `"`) {
			message += ", it appears you forgot to terminate a string, or attempted to write a multiline string which is invalid"
		}
	}
	text := "Parse error on line " + strconv.Itoa(yylineno+1) + ":\n" + l.showPosition() + "\n"
	switch {
	case message != "":
		text += message
	case len(expected) > 1:
		text += "Expected one of: " + strings.Join(expected, ", ")
	default:
		text += "Expected: " + strings.Join(expected, ", ")
	}
	if strings.HasSuffix(strings.Trim(l.pastInput(), " \t\n\r\x00\x0B"), ",") {
		text += " - It appears you have an extra trailing comma"
	}
	return &Error{Message: text, Line: l.yylineno}
}

// reduce follows seld/jsonlint's performAction for the values that matter here: strings, null, and
// object keys for duplicate detection.
func (p *parser) reduce(rule, length int, yytext string, yylineno int) (any, bool, *Error) {
	top := len(p.vstack) - 1
	token := p.vstack[len(p.vstack)-max(length, 1)]
	switch rule {
	case 1:
		token = unescape(yytext)
	case 2, 4, 5, 18, 20, 21:
		token = otherValue{}
	case 3:
		token = nullValue{}
	case 6:
		return nil, true, nil
	case 13:
		token = &memberSet{keys: map[string]bool{}}
	case 14, 19:
		token = p.vstack[top-1]
		if _, ok := token.(*memberSet); !ok && rule == 19 {
			token = otherValue{}
		}
	case 15:
		key, _ := p.vstack[top-2].(string)
		_, isNull := p.vstack[top].(nullValue)
		token = member{key: key, isNull: isNull}
	case 16:
		m := p.vstack[top].(member)
		set := &memberSet{keys: map[string]bool{}}
		set.keys[p.key(m.key)] = !m.isNull
		token = set
	case 17:
		set := p.vstack[top-2].(*memberSet)
		m := p.vstack[top].(member)
		key := p.key(m.key)
		if p.flags&DetectKeyConflicts != 0 && set.keys[key] {
			text := "Parse error on line " + strconv.Itoa(yylineno+1) + ":\n" + p.lexer.showPosition() + "\nDuplicate key: " + m.key
			return nil, false, &Error{Message: text, Line: yylineno + 1, DuplicateKey: m.key}
		}
		set.keys[key] = !m.isNull
		token = set
	}
	return token, false, nil
}

// key is how PHP compares the key: as an array key in assoc mode, as a property name otherwise.
func (p *parser) key(name string) string {
	if p.flags&ParseToAssoc == 0 {
		return name
	}
	k := phpjson.StrKey(name)
	if k.IsInt() {
		return "\x00int:" + k.String()
	}
	return name
}

func unescape(s string) string {
	return escapeSequence.ReplaceAllStringFunc(s, func(m string) string {
		switch m {
		case `\\`:
			return `\`
		case `\"`:
			return `"`
		case `\b`:
			return "\b"
		case `\f`:
			return "\f"
		case `\n`:
			return "\n"
		case `\r`:
			return "\r"
		case `\t`:
			return "\t"
		case `\/`:
			return "/"
		}
		return html.UnescapeString("&#x" + strings.TrimLeft(m[2:], "0") + ";")
	})
}

func contains(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}
