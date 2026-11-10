package phpjson

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"strconv"
	"strings"
)

// ErrSyntax is returned when PHP's json_decode would fail and return null.
var ErrSyntax = errors.New("invalid JSON")

// maxDepth is json_decode's default nesting limit.
const maxDepth = 512

// Decode parses data as PHP's json_decode does. With assoc, objects become arrays; without it they become
// stdClass objects. Duplicate keys keep the first position and the last value.
func Decode(data []byte, assoc bool) (any, error) {
	if len(bytes.TrimLeft(data, " \t\r\n")) == 0 {
		return nil, ErrSyntax
	}
	dec := jsontext.NewDecoder(bytes.NewReader(data), jsontext.AllowDuplicateNames(true))
	v, err := decodeValue(dec, assoc, 0)
	if err != nil {
		return nil, ErrSyntax
	}
	if len(bytes.TrimLeft(data[dec.InputOffset():], " \t\r\n")) > 0 {
		return nil, ErrSyntax
	}
	return v, nil
}

// DecodeString is Decode for a string.
func DecodeString(data string, assoc bool) (any, error) {
	return Decode([]byte(data), assoc)
}

func decodeValue(dec *jsontext.Decoder, assoc bool, depth int) (any, error) {
	tok, err := dec.ReadToken()
	if err != nil {
		return nil, err
	}
	switch tok.Kind() {
	case '{':
		if depth >= maxDepth {
			return nil, ErrSyntax
		}
		out := NewArray()
		out.Object = !assoc
		for dec.PeekKind() != '}' {
			name, err := dec.ReadToken()
			if err != nil {
				return nil, err
			}
			// A token is only valid until the next decoder call, so the key is copied out first.
			key := name.String()
			if !assoc && strings.HasPrefix(key, "\x00") {
				return nil, ErrSyntax
			}
			item, err := decodeValue(dec, assoc, depth+1)
			if err != nil {
				return nil, err
			}
			out.SetString(key, item)
		}
		_, err = dec.ReadToken()
		return out, err
	case '[':
		if depth >= maxDepth {
			return nil, ErrSyntax
		}
		out := NewArray()
		for dec.PeekKind() != ']' {
			item, err := decodeValue(dec, assoc, depth+1)
			if err != nil {
				return nil, err
			}
			out.Append(item)
		}
		_, err = dec.ReadToken()
		return out, err
	case '"':
		return tok.String(), nil
	case '0':
		return parseNumber(tok.String()), nil
	case 't':
		return true, nil
	case 'f':
		return false, nil
	}
	return nil, nil
}

// parseNumber follows PHP: an integer literal that fits in 64 bits is an int, anything else a float.
func parseNumber(text string) any {
	if !strings.ContainsAny(text, ".eE") {
		if n, err := strconv.ParseInt(text, 10, 64); err == nil {
			return n
		}
	}
	f, _ := strconv.ParseFloat(text, 64)
	return f
}
