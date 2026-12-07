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
	d := &decoder{dec: jsontext.NewDecoder(bytes.NewReader(data), jsontext.AllowDuplicateNames(true)), assoc: assoc}
	v, err := d.value(0)
	if err != nil {
		return nil, ErrSyntax
	}
	if len(bytes.TrimLeft(data[d.dec.InputOffset():], " \t\r\n")) > 0 {
		return nil, ErrSyntax
	}
	return v, nil
}

// DecodeString is Decode for a string.
func DecodeString(data string, assoc bool) (any, error) {
	return Decode([]byte(data), assoc)
}

// decoder builds PHP values from JSON tokens. Entries of the objects and lists being read wait on
// shared stacks, so each array is allocated once at its final size.
type decoder struct {
	dec    *jsontext.Decoder
	assoc  bool
	keys   []Key
	values []any
	// names holds the object keys read so far: metadata repeats the same few keys in every entry.
	names map[string]string
}

// name reads an object key, sharing one string per distinct key.
func (d *decoder) name() (string, error) {
	raw, err := d.dec.ReadValue()
	if err != nil {
		return "", err
	}
	content := raw[1 : len(raw)-1]
	if bytes.IndexByte(content, '\\') >= 0 {
		unquoted, err := jsontext.AppendUnquote(nil, raw)
		return string(unquoted), err
	}
	if name, ok := d.names[string(content)]; ok {
		return name, nil
	}
	if d.names == nil {
		d.names = map[string]string{}
	}
	name := string(content)
	d.names[name] = name
	return name, nil
}

// str reads a string token, copying it straight from the input when it has no escapes.
func (d *decoder) str() (string, error) {
	raw, err := d.dec.ReadValue()
	if err != nil {
		return "", err
	}
	if content := raw[1 : len(raw)-1]; bytes.IndexByte(content, '\\') < 0 {
		return string(content), nil
	}
	unquoted, err := jsontext.AppendUnquote(nil, raw)
	return string(unquoted), err
}

func (d *decoder) value(depth int) (any, error) {
	switch d.dec.PeekKind() {
	case '"':
		return d.str()
	case '{', '[':
		if depth >= maxDepth {
			return nil, ErrSyntax
		}
	}
	tok, err := d.dec.ReadToken()
	if err != nil {
		return nil, err
	}
	switch tok.Kind() {
	case '{':
		keyBase, valueBase := len(d.keys), len(d.values)
		for d.dec.PeekKind() != '}' {
			key, err := d.name()
			if err != nil {
				return nil, err
			}
			if !d.assoc && strings.HasPrefix(key, "\x00") {
				return nil, ErrSyntax
			}
			item, err := d.value(depth + 1)
			if err != nil {
				return nil, err
			}
			d.keys = append(d.keys, StrKey(key))
			d.values = append(d.values, item)
		}
		if _, err := d.dec.ReadToken(); err != nil {
			return nil, err
		}
		keys, values := d.keys[keyBase:], d.values[valueBase:]
		out := &Array{Object: !d.assoc, keys: make([]Key, 0, len(keys)), values: make([]any, 0, len(keys))}
		for i, key := range keys {
			out.Set(key, values[i])
		}
		d.keys, d.values = d.keys[:keyBase], d.values[:valueBase]
		return out, nil
	case '[':
		base := len(d.values)
		for d.dec.PeekKind() != ']' {
			item, err := d.value(depth + 1)
			if err != nil {
				return nil, err
			}
			d.values = append(d.values, item)
		}
		if _, err := d.dec.ReadToken(); err != nil {
			return nil, err
		}
		out := newList(d.values[base:])
		d.values = d.values[:base]
		return out, nil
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
