// Package phpjson reads JSON keeping key order and number text, and writes it the way PHP's json_encode does.
package phpjson

import (
	"bytes"
	"encoding/json/jsontext"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

// Value is a JSON value that keeps object key order and the original text of numbers,
// so a file can be written back byte for byte.
type Value struct {
	Kind   jsontext.Kind // '{', '[', '"', '0', 't', 'f' or 'n'
	Text   string        // string contents, or the number's original text
	Keys   []string      // object keys, in order
	Values []Value       // object values in key order, or array items
}

// Parse reads data into a Value. A repeated object key keeps the first key's position with the last
// value, as json_decode does.
func Parse(data []byte) (Value, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(data), jsontext.AllowDuplicateNames(true))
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
			if i := slices.Index(v.Keys, key); i >= 0 {
				v.Values[i] = item
			} else {
				v.Keys, v.Values = append(v.Keys, key), append(v.Values, item)
			}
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
				WriteString(b, v.Keys[i], true)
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
			WriteString(b, v.Keys[i], false)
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

// WriteCompact writes v on one line with Composer's string escaping, keeping objects as objects.
func WriteCompact(b *strings.Builder, v Value) {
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
			WriteString(b, v.Keys[i], true)
			b.WriteString(": ")
		}
		WriteCompact(b, item)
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
	return FormatFloat(f, false)
}

// FormatFloat prints a float as json_encode and var_export do with serialize_precision -1: the shortest
// digits that round-trip, in exponent form like zend_gcvt past 17 digits. upper selects var_export's "E".
func FormatFloat(f float64, upper bool) string {
	e := "e"
	if upper {
		e = "E"
	}
	return gcvt(f, -1, 17, e)
}

// FormatFloatString prints a float as PHP's string conversion does, with the default precision of 14.
func FormatFloatString(f float64) string {
	return gcvt(f, 14, 14, "E")
}

// gcvt follows php_gcvt: digits significant digits (-1 for the shortest round trip), exponent form when
// the decimal point falls past limit digits or before 1e-4.
func gcvt(f float64, digits, limit int, e string) string {
	sign := ""
	if math.Signbit(f) {
		sign, f = "-", -f
	}
	if f == 0 {
		return sign + "0"
	}
	precision := -1
	if digits > 0 {
		precision = digits - 1
	}
	mantissa, exponent, _ := strings.Cut(strconv.FormatFloat(f, 'e', precision, 64), "e")
	significant := strings.TrimRight(strings.Replace(mantissa, ".", "", 1), "0")
	if significant == "" {
		significant = "0"
	}
	exp, _ := strconv.Atoi(exponent)
	// decpt is where the decimal point falls after the first digit, as zend_dtoa reports it.
	decpt := exp + 1
	if decpt > limit || decpt < -3 {
		fraction := significant[1:]
		if fraction == "" {
			fraction = "0"
		}
		expSign := "+"
		if exp < 0 {
			expSign, exp = "-", -exp
		}
		return sign + significant[:1] + "." + fraction + e + expSign + strconv.Itoa(exp)
	}
	switch {
	case decpt <= 0:
		return sign + "0." + strings.Repeat("0", -decpt) + significant
	case decpt >= len(significant):
		return sign + significant + strings.Repeat("0", decpt-len(significant))
	default:
		return sign + significant[:decpt] + "." + significant[decpt:]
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
		WriteString(b, v.Text, unescaped)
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

// WriteString follows PHP's json_encode escaping. With unescaped set it matches JSON_UNESCAPED_SLASHES |
// JSON_UNESCAPED_UNICODE, which still escapes U+2028 and U+2029.
func WriteString(b *strings.Builder, s string, unescaped bool) {
	var flags Flags
	if unescaped {
		flags = UnescapedSlashes | UnescapedUnicode
	}
	writeStringFlags(b, s, flags)
}
