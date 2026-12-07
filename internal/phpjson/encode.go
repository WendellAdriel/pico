package phpjson

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Flags are the json_encode options Pico uses.
type Flags int

const (
	UnescapedSlashes Flags = 1 << iota
	PrettyPrint
	UnescapedUnicode
)

// ComposerFlags are JsonFile::encode's defaults: JSON_UNESCAPED_SLASHES | JSON_PRETTY_PRINT | JSON_UNESCAPED_UNICODE.
const ComposerFlags = UnescapedSlashes | PrettyPrint | UnescapedUnicode

var (
	// ErrUTF8 is json_encode's JSON_ERROR_UTF8.
	ErrUTF8 = errors.New("Malformed UTF-8 characters, possibly incorrectly encoded")
	// ErrInfOrNaN is json_encode's JSON_ERROR_INF_OR_NAN.
	ErrInfOrNaN = errors.New("Inf and NaN cannot be JSON encoded")
)

// Encode writes v as PHP's json_encode does with flags.
func Encode(v any, flags Flags) (string, error) {
	var b strings.Builder
	if err := encodeValue(&b, v, flags, ""); err != nil {
		return "", err
	}
	return b.String(), nil
}

// MustEncode is Encode for values known to be valid, such as keys and strings already checked as UTF-8.
func MustEncode(v any, flags Flags) string {
	s, err := Encode(v, flags)
	if err != nil {
		panic(err)
	}
	return s
}

func encodeValue(b *strings.Builder, v any, flags Flags, indent string) error {
	switch v := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if v {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case int64:
		b.WriteString(strconv.FormatInt(v, 10))
	case int:
		b.WriteString(strconv.Itoa(v))
	case float64:
		if math.IsInf(v, 0) || math.IsNaN(v) {
			return ErrInfOrNaN
		}
		b.WriteString(FormatFloat(v, false))
	case string:
		return encodeString(b, v, flags)
	case *Array:
		return encodePHPArray(b, v, flags, indent)
	default:
		return errors.New("Type is not supported")
	}
	return nil
}

func encodePHPArray(b *strings.Builder, a *Array, flags Flags, indent string) error {
	list := !a.Object && a.IsList()
	open, end := "{", "}"
	if list {
		open, end = "[", "]"
	}
	if a.Len() == 0 {
		b.WriteString(open + end)
		return nil
	}
	pretty := flags&PrettyPrint != 0
	inner := indent + "    "
	b.WriteString(open)
	for i, k := range a.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		if pretty {
			b.WriteString("\n" + inner)
		}
		if !list {
			if err := encodeString(b, k.String(), flags); err != nil {
				return err
			}
			b.WriteByte(':')
			if pretty {
				b.WriteByte(' ')
			}
		}
		if err := encodeValue(b, a.values[i], flags, inner); err != nil {
			return err
		}
	}
	if pretty {
		b.WriteString("\n" + indent)
	}
	b.WriteString(end)
	return nil
}

func encodeString(b *strings.Builder, s string, flags Flags) error {
	if !utf8.ValidString(s) {
		return ErrUTF8
	}
	writeStringFlags(b, s, flags)
	return nil
}

// writeStringFlags follows PHP's json_encode string escaping for any mix of the slash and unicode flags.
func writeStringFlags(b *strings.Builder, s string, flags Flags) {
	b.WriteByte('"')
	// Characters written as they are go out in runs, between the ones the switch escapes.
	start := 0
	for i, r := range s {
		if plainJSONRune(r, flags) {
			continue
		}
		b.WriteString(s[start:i])
		_, size := utf8.DecodeRuneInString(s[i:])
		start = i + size
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '/' && flags&UnescapedSlashes == 0:
			b.WriteString(`\/`)
		case r == '\b':
			b.WriteString(`\b`)
		case r == '\f':
			b.WriteString(`\f`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20, r == 0x2028, r == 0x2029:
			writeUnicodeEscape(b, r)
		case r < utf8.RuneSelf || flags&UnescapedUnicode != 0:
			b.WriteRune(r)
		case r > 0xFFFF:
			r -= 0x10000
			writeUnicodeEscape(b, 0xD800+(r>>10))
			writeUnicodeEscape(b, 0xDC00+(r&0x3FF))
		default:
			writeUnicodeEscape(b, r)
		}
	}
	b.WriteString(s[start:])
	b.WriteByte('"')
}

// plainJSONRune reports whether json_encode writes r as it is. An invalid byte decodes as RuneError, which
// the escaping switch writes as U+FFFD.
func plainJSONRune(r rune, flags Flags) bool {
	if r < utf8.RuneSelf {
		return r >= 0x20 && r != '"' && r != '\\' && (r != '/' || flags&UnescapedSlashes != 0)
	}
	return flags&UnescapedUnicode != 0 && r != 0x2028 && r != 0x2029 && r != utf8.RuneError
}

func writeUnicodeEscape(b *strings.Builder, r rune) {
	const hex = "0123456789abcdef"
	b.WriteString(`\u`)
	b.WriteByte(hex[r>>12&0xF])
	b.WriteByte(hex[r>>8&0xF])
	b.WriteByte(hex[r>>4&0xF])
	b.WriteByte(hex[r&0xF])
}
