package yamlfile

import (
	"strings"
	"unicode/utf8"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// keywords are the plain scalars YAML 1.1 or 1.2 readers resolve to null or a boolean, plus the merge key.
var keywords = map[string]bool{}

func init() {
	for _, word := range strings.Fields("~ null Null NULL true True TRUE false False FALSE y Y yes Yes YES n N no No NO on On ON off Off OFF << =") {
		keywords[word] = true
	}
}

// number matches YAML 1.1 and 1.2 integers (binary, octal, hex, sexagesimal), floats, infinity and NaN.
var number = lazyregexp.New(`^(?:` +
	`[-+]?(?:0b[01_]+|0o?[0-7_]+|0x[0-9a-fA-F_]+|[0-9][0-9_]*(?::[0-5]?[0-9])*)` +
	`|[-+]?(?:[0-9][0-9_]*(?::[0-5]?[0-9])*)?\.[0-9_]*(?:[eE][-+]?[0-9]+)?` +
	`|[-+]?[0-9][0-9_]*[eE][-+]?[0-9]+` +
	`|[-+]?\.(?:inf|Inf|INF)|\.(?:nan|NaN|NAN)` +
	`)$`)

// retyped reports whether a YAML reader resolves plain s to null, a boolean, a number or a date.
func retyped(s string) bool {
	if len(s) <= 5 && keywordStart[s[0]] && keywords[s] {
		return true
	}
	if s[0] >= '0' && s[0] <= '9' && isDate(s) {
		return true
	}
	unsigned := s
	if s[0] == '+' || s[0] == '-' {
		unsigned = s[1:]
	}
	hex := strings.HasPrefix(unsigned, "0x")
	dots := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '.' {
			dots++
		}
		if dots > 1 || !numberByte[s[i]] && (!hex || !isHexDigit(s[i])) {
			return false
		}
	}
	return number.MatchString(s)
}

var keywordStart = byteSet("~nNtTfFyYoO<=")

// numberByte holds the bytes a YAML number can contain outside a hex literal.
var numberByte = byteSet("0123456789_.:+-eExobiINFnaf")

// indicator holds the bytes that cannot start a plain scalar.
var indicator = byteSet("-?:,[]{}#&*!|>'\"%@` ")

// flowIndicator holds the bytes that end a plain scalar inside a flow map.
var flowIndicator = byteSet(",[]{}")

func byteSet(chars string) (set [256]bool) {
	for i := 0; i < len(chars); i++ {
		set[chars[i]] = true
	}
	return set
}

func isHexDigit(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// isDate matches the start of a YAML 1.1 timestamp, YYYY-M-D.
func isDate(s string) bool {
	year, rest, ok := strings.Cut(s, "-")
	if !ok || len(year) != 4 || strings.Trim(year, "0123456789") != "" {
		return false
	}
	month, day, ok := strings.Cut(rest, "-")
	if !ok || len(month) < 1 || len(month) > 2 || strings.Trim(month, "0123456789") != "" || day == "" {
		return false
	}
	return day[0] >= '0' && day[0] <= '9'
}

// Plain reports whether s reads back as the same string without quotes. In a flow map, the flow
// indicators end a plain scalar too.
func Plain(s string, flow bool) bool {
	if s == "" || indicator[s[0]] || s[len(s)-1] == ' ' || s[len(s)-1] == ':' {
		return false
	}
	unicode := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c < ' ' || c == 0x7f:
			return false
		case c >= 0x80:
			unicode = true
		case c == ':' && s[i+1] == ' ', c == '#' && s[i-1] == ' ', flow && flowIndicator[c]:
			return false
		}
	}
	if unicode && !PlainRunes(s) {
		return false
	}
	return !retyped(s)
}

// PlainRunes rejects invalid UTF-8 and the characters YAML 1.1 reads as line breaks or a byte order mark.
func PlainRunes(s string) bool {
	for _, r := range s {
		if r == 0x85 || r == 0x2028 || r == 0x2029 || r == 0xfeff || r == utf8.RuneError {
			return false
		}
	}
	return true
}

// WriteScalar writes s plain when it reads back unchanged, otherwise as a JSON string, which YAML reads
// as a double-quoted scalar.
func WriteScalar(b *strings.Builder, s string, flow bool) {
	if Plain(s, flow) {
		b.WriteString(s)
		return
	}
	phpjson.WriteString(b, s, true)
}

// HasControl reports whether s holds an ASCII control character.
func HasControl(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < ' ' || s[i] == 0x7f {
			return true
		}
	}
	return false
}
