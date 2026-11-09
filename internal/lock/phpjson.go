// Package lock reads and writes composer.lock exactly as Composer does, computes Composer's content hash,
// and holds Pico's compact pico.lock and the machine-local index built from it (decision 0002).
package lock

import (
	"bytes"
	"encoding/json/jsontext"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Value is a JSON value that keeps object key order and the original text of numbers,
// so a file can be written back byte for byte.
type Value struct {
	Kind   jsontext.Kind // '{', '[', '"', '0', 't', 'f' or 'n'
	Text   string        // string contents, or the number's original text
	Keys   []string      // object keys, in order
	Values []Value       // object values in key order, or array items
}

func Parse(data []byte) (Value, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(data))
	v, err := parseValue(dec)
	if err != nil {
		return Value{}, err
	}
	if _, err := dec.ReadToken(); err == nil {
		return Value{}, fmt.Errorf("trailing data after JSON value")
	}
	return v, nil
}

func parseValue(dec *jsontext.Decoder) (Value, error) {
	tok, err := dec.ReadToken()
	if err != nil {
		return Value{}, err
	}
	v := Value{Kind: tok.Kind()}
	switch tok.Kind() {
	case '{':
		for dec.PeekKind() != '}' {
			tok, err := dec.ReadToken()
			if err != nil {
				return Value{}, err
			}
			// A token is only valid until the next decoder call, so the key is copied out first.
			key := tok.String()
			item, err := parseValue(dec)
			if err != nil {
				return Value{}, err
			}
			v.Keys, v.Values = append(v.Keys, key), append(v.Values, item)
		}
		_, err = dec.ReadToken()
	case '[':
		for dec.PeekKind() != ']' {
			item, err := parseValue(dec)
			if err != nil {
				return Value{}, err
			}
			v.Values = append(v.Values, item)
		}
		_, err = dec.ReadToken()
	case '"', '0':
		v.Text = tok.String()
	}
	return v, err
}

// Get returns the value under key in an object.
func (v Value) Get(key string) (Value, bool) {
	for i, k := range v.Keys {
		if k == key {
			return v.Values[i], true
		}
	}
	return Value{}, false
}

// EncodePretty writes v as Composer writes JSON files: json_encode with JSON_PRETTY_PRINT,
// JSON_UNESCAPED_SLASHES and JSON_UNESCAPED_UNICODE, four-space indent, no trailing newline.
func EncodePretty(v Value) []byte {
	var b strings.Builder
	encode(&b, v, "")
	return []byte(b.String())
}

// EncodePHPArray writes v as PHP's json_encode with no flags writes it after json_decode(..., true):
// compact, slashes and non-ASCII escaped, empty objects become [], and objects keyed 0..n-1 become lists.
func EncodePHPArray(v Value) []byte {
	var b strings.Builder
	encodeArray(&b, v)
	return []byte(b.String())
}

func encode(b *strings.Builder, v Value, indent string) {
	inner := indent + "    "
	switch v.Kind {
	case '{', '[':
		open, end := "{", "}"
		if v.Kind == '[' {
			open, end = "[", "]"
		}
		if len(v.Values) == 0 {
			b.WriteString(open + end)
			return
		}
		b.WriteString(open + "\n")
		for i, item := range v.Values {
			b.WriteString(inner)
			if v.Kind == '{' {
				writeString(b, v.Keys[i], true)
				b.WriteString(": ")
			}
			encode(b, item, inner)
			if i < len(v.Values)-1 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
		b.WriteString(indent + end)
	default:
		writeScalar(b, v, true)
	}
}

func encodeArray(b *strings.Builder, v Value) {
	switch {
	case v.Kind == '[' || (v.Kind == '{' && isList(v.Keys)):
		b.WriteByte('[')
		for i, item := range v.Values {
			if i > 0 {
				b.WriteByte(',')
			}
			encodeArray(b, item)
		}
		b.WriteByte(']')
	case v.Kind == '{':
		b.WriteByte('{')
		for i, item := range v.Values {
			if i > 0 {
				b.WriteByte(',')
			}
			writeString(b, v.Keys[i], false)
			b.WriteByte(':')
			encodeArray(b, item)
		}
		b.WriteByte('}')
	case v.Kind == '0':
		b.WriteString(phpNumber(v.Text))
	default:
		writeScalar(b, v, false)
	}
}

// encodeCompact writes v on one line with Composer's string escaping, keeping objects as objects.
func encodeCompact(b *strings.Builder, v Value) {
	if v.Kind != '{' && v.Kind != '[' {
		writeScalar(b, v, true)
		return
	}
	open, end := byte('{'), byte('}')
	if v.Kind == '[' {
		open, end = '[', ']'
	}
	b.WriteByte(open)
	for i, item := range v.Values {
		if i > 0 {
			b.WriteString(", ")
		}
		if v.Kind == '{' {
			writeString(b, v.Keys[i], true)
			b.WriteString(": ")
		}
		encodeCompact(b, item)
	}
	b.WriteByte(end)
}

// phpNumber writes a JSON number as PHP's json_encode writes it after json_decode: an integer literal that
// fits in 64 bits stays an integer, anything else becomes a float printed with serialize_precision -1.
func phpNumber(text string) string {
	if !strings.ContainsAny(text, ".eE") {
		if n, err := strconv.ParseInt(text, 10, 64); err == nil {
			return strconv.FormatInt(n, 10)
		}
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return text
	}
	sign := ""
	if math.Signbit(f) {
		sign, f = "-", -f
	}
	// Shortest digits that round-trip, as d.ddde±x; decpt is where the decimal point falls after the first digit.
	mantissa, exponent, _ := strings.Cut(strconv.FormatFloat(f, 'e', -1, 64), "e")
	digits := strings.Replace(mantissa, ".", "", 1)
	exp, _ := strconv.Atoi(exponent)
	decpt := exp + 1
	if f == 0 {
		return sign + "0"
	}
	// PHP's gcvt switches to exponent form past 17 digits before the point or below 1e-4.
	if decpt > 17 || decpt < -3 {
		fraction := digits[1:]
		if fraction == "" {
			fraction = "0"
		}
		expSign := "+"
		if exp < 0 {
			expSign, exp = "-", -exp
		}
		return sign + digits[:1] + "." + fraction + "e" + expSign + strconv.Itoa(exp)
	}
	switch {
	case decpt <= 0:
		return sign + "0." + strings.Repeat("0", -decpt) + digits
	case decpt >= len(digits):
		return sign + digits + strings.Repeat("0", decpt-len(digits))
	default:
		return sign + digits[:decpt] + "." + digits[decpt:]
	}
}

// isList reports whether PHP turns an object with these keys into a list: none at all, or exactly "0".."n-1".
func isList(keys []string) bool {
	for i, k := range keys {
		if k != strconv.Itoa(i) {
			return false
		}
	}
	return true
}

func writeScalar(b *strings.Builder, v Value, unescaped bool) {
	switch v.Kind {
	case '"':
		writeString(b, v.Text, unescaped)
	case '0':
		b.WriteString(v.Text)
	case 't':
		b.WriteString("true")
	case 'f':
		b.WriteString("false")
	case 'n':
		b.WriteString("null")
	}
}

// writeString follows PHP's json_encode escaping. With unescaped set it matches JSON_UNESCAPED_SLASHES |
// JSON_UNESCAPED_UNICODE, which still escapes U+2028 and U+2029.
func writeString(b *strings.Builder, s string, unescaped bool) {
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '/' && !unescaped:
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
			fmt.Fprintf(b, `\u%04x`, r)
		case r < utf8.RuneSelf || unescaped:
			b.WriteRune(r)
		case r > 0xFFFF:
			r -= 0x10000
			fmt.Fprintf(b, `\u%04x\u%04x`, 0xD800+(r>>10), 0xDC00+(r&0x3FF))
		default:
			fmt.Fprintf(b, `\u%04x`, r)
		}
	}
	b.WriteByte('"')
}
