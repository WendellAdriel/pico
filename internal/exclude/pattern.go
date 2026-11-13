package exclude

import (
	"errors"
	"strings"
)

// The patterns Composer builds from globs use lookaheads and possessive quantifiers, which Go's regexp
// lacks. This is a backtracking matcher for the PCRE subset globToRegex emits.

type nodeKind int

const (
	literal nodeKind = iota
	class
	group
	notDot   // (?=[^\.])
	boundary // (?=$|/)
	begin    // ^
	end      // $
)

type node struct {
	kind     nodeKind
	char     byte
	set      *[256]bool
	alts     [][]*node
	min, max int // max -1 is unbounded
}

var errUnsupported = errors.New("unsupported pattern")

// pattern is a compiled PCRE pattern searched anywhere in the subject, like preg_match.
type pattern []*node

func compile(source string) (pattern, error) {
	p := &parser{src: source}
	seq, err := p.sequence()
	if err != nil {
		return nil, err
	}
	if p.pos < len(p.src) {
		return nil, errUnsupported
	}
	return seq, nil
}

func (p pattern) match(s string) bool {
	for start := 0; start <= len(s); start++ {
		if matchSeq(p, s, start, func(int) bool { return true }) {
			return true
		}
	}
	return false
}

type parser struct {
	src string
	pos int
}

func (p *parser) sequence() ([]*node, error) {
	var seq []*node
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if c == '|' || c == ')' {
			return seq, nil
		}
		atom, err := p.atom()
		if err != nil {
			return nil, err
		}
		if err := p.quantifier(atom); err != nil {
			return nil, err
		}
		seq = append(seq, atom)
	}
	return seq, nil
}

func (p *parser) atom() (*node, error) {
	rest := p.src[p.pos:]
	switch {
	case strings.HasPrefix(rest, `(?=[^\.])`):
		p.pos += len(`(?=[^\.])`)
		return &node{kind: notDot, min: 1, max: 1}, nil
	case strings.HasPrefix(rest, `(?=$|/)`):
		p.pos += len(`(?=$|/)`)
		return &node{kind: boundary, min: 1, max: 1}, nil
	case rest[0] == '(':
		return p.group()
	case rest[0] == '[':
		return p.class()
	case rest[0] == '^':
		p.pos++
		return &node{kind: begin, min: 1, max: 1}, nil
	case rest[0] == '$':
		p.pos++
		return &node{kind: end, min: 1, max: 1}, nil
	case rest[0] == '*' || rest[0] == '+' || rest[0] == '?' || rest[0] == '.' || rest[0] == '{':
		return nil, errUnsupported
	}
	c, err := p.char()
	if err != nil {
		return nil, err
	}
	return &node{kind: literal, char: c, min: 1, max: 1}, nil
}

// char reads one literal byte, unescaping punctuation. Escapes such as \d never come out of globToRegex.
func (p *parser) char() (byte, error) {
	c := p.src[p.pos]
	p.pos++
	if c != '\\' {
		return c, nil
	}
	if p.pos == len(p.src) || isAlnum(p.src[p.pos]) {
		return 0, errUnsupported
	}
	c = p.src[p.pos]
	p.pos++
	return c, nil
}

func (p *parser) group() (*node, error) {
	p.pos++
	if strings.HasPrefix(p.src[p.pos:], "?:") {
		p.pos += 2
	} else if strings.HasPrefix(p.src[p.pos:], "?") {
		return nil, errUnsupported
	}
	n := &node{kind: group, min: 1, max: 1}
	for {
		seq, err := p.sequence()
		if err != nil {
			return nil, err
		}
		n.alts = append(n.alts, seq)
		if p.pos == len(p.src) {
			return nil, errUnsupported
		}
		p.pos++
		if p.src[p.pos-1] == ')' {
			return n, nil
		}
	}
}

// class reads a bracket expression: an optional ^, a leading ] taken literally, ranges and escapes.
func (p *parser) class() (*node, error) {
	p.pos++
	var set [256]bool
	negate := strings.HasPrefix(p.src[p.pos:], "^")
	if negate {
		p.pos++
	}
	first := true
	for {
		if p.pos == len(p.src) {
			return nil, errUnsupported
		}
		if p.src[p.pos] == ']' && !first {
			p.pos++
			break
		}
		if strings.HasPrefix(p.src[p.pos:], "[:") {
			return nil, errUnsupported
		}
		first = false
		low, err := p.char()
		if err != nil {
			return nil, err
		}
		high := low
		if p.pos+1 < len(p.src) && p.src[p.pos] == '-' && p.src[p.pos+1] != ']' {
			p.pos++
			if high, err = p.char(); err != nil {
				return nil, err
			}
			if high < low {
				return nil, errUnsupported
			}
		}
		for c := int(low); c <= int(high); c++ {
			set[c] = true
		}
	}
	if negate {
		for c := range set {
			set[c] = !set[c]
		}
	}
	return &node{kind: class, set: &set, min: 1, max: 1}, nil
}

func (p *parser) quantifier(n *node) error {
	if p.pos == len(p.src) {
		return nil
	}
	switch p.src[p.pos] {
	case '*':
		n.min, n.max = 0, -1
	case '+':
		n.min, n.max = 1, -1
	case '?':
		n.min, n.max = 0, 1
	default:
		return nil
	}
	if n.kind != literal && n.kind != class && n.kind != group {
		return errUnsupported
	}
	p.pos++
	// A possessive + never changes the outcome here: globToRegex only puts it on [^/] before a slash.
	if p.pos < len(p.src) && p.src[p.pos] == '+' {
		p.pos++
	}
	return nil
}

func matchSeq(seq []*node, s string, i int, next func(int) bool) bool {
	if len(seq) == 0 {
		return next(i)
	}
	return matchRepeat(seq[0], s, i, 0, func(j int) bool { return matchSeq(seq[1:], s, j, next) })
}

// matchRepeat is greedy: it tries one more repetition before handing over.
func matchRepeat(n *node, s string, i, count int, next func(int) bool) bool {
	if n.max < 0 || count < n.max {
		more := matchOne(n, s, i, func(j int) bool {
			// An empty repetition past the minimum would loop forever.
			return (j != i || count < n.min) && matchRepeat(n, s, j, count+1, next)
		})
		if more {
			return true
		}
	}
	return count >= n.min && next(i)
}

func matchOne(n *node, s string, i int, next func(int) bool) bool {
	switch n.kind {
	case literal:
		return i < len(s) && s[i] == n.char && next(i+1)
	case class:
		return i < len(s) && n.set[s[i]] && next(i+1)
	case group:
		for _, alt := range n.alts {
			if matchSeq(alt, s, i, next) {
				return true
			}
		}
		return false
	case notDot:
		return i < len(s) && s[i] != '.' && next(i)
	case boundary:
		return (i == len(s) || s[i] == '/') && next(i)
	case begin:
		return i == 0 && next(i)
	default:
		return (i == len(s) || (i == len(s)-1 && s[i] == '\n')) && next(i)
	}
}

func isAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}
