package phpjson

import (
	"math"
	"strconv"
	"strings"
)

// Serialize is PHP's serialize for decoded JSON values.
func Serialize(v any) string {
	var b strings.Builder
	serialize(&b, v)
	return b.String()
}

func serialize(b *strings.Builder, v any) {
	switch v := v.(type) {
	case nil:
		b.WriteString("N;")
	case bool:
		if v {
			b.WriteString("b:1;")
		} else {
			b.WriteString("b:0;")
		}
	case int64:
		b.WriteString("i:" + strconv.FormatInt(v, 10) + ";")
	case float64:
		b.WriteString("d:" + serializeFloat(v) + ";")
	case string:
		b.WriteString("s:" + strconv.Itoa(len(v)) + `:"` + v + `";`)
	case *Array:
		b.WriteString("a:" + strconv.Itoa(v.Len()) + ":{")
		for _, key := range v.Keys() {
			if key.IsInt() {
				b.WriteString("i:" + key.String() + ";")
			} else {
				serialize(b, key.String())
			}
			value, _ := v.Get(key)
			serialize(b, value)
		}
		b.WriteString("}")
	}
}

func serializeFloat(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NAN"
	case math.IsInf(f, 1):
		return "INF"
	case math.IsInf(f, -1):
		return "-INF"
	}
	return FormatFloat(f, true)
}
