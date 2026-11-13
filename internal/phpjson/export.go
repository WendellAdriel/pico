package phpjson

import (
	"strconv"
	"strings"
)

// DebugType is PHP's get_debug_type for decoded JSON values.
func DebugType(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case int64:
		return "int"
	case float64:
		return "float"
	case *Array:
		return "array"
	}
	return "string"
}

// exportEscapes are var_export's escapes for single-quoted strings.
var exportEscapes = strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\x00", `' . "\0" . '`)

// VarExport is PHP's var_export for decoded JSON values, nested arrays indented by indent.
func VarExport(v any, indent string) string {
	switch v := v.(type) {
	case nil:
		return "NULL"
	case bool:
		return strconv.FormatBool(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		s := FormatFloat(v, true)
		if !strings.ContainsAny(s, ".EN") {
			s += ".0"
		}
		return s
	case string:
		return "'" + exportEscapes.Replace(v) + "'"
	case *Array:
		var b strings.Builder
		b.WriteString("array (\n")
		for _, key := range v.Keys() {
			value, _ := v.Get(key)
			b.WriteString(indent + "  ")
			if key.IsInt() {
				b.WriteString(key.String())
			} else {
				b.WriteString(VarExport(key.String(), ""))
			}
			b.WriteString(" => ")
			if _, nested := value.(*Array); nested {
				b.WriteString("\n" + indent + "  " + VarExport(value, indent+"  "))
			} else {
				b.WriteString(VarExport(value, indent+"  "))
			}
			b.WriteString(",\n")
		}
		b.WriteString(indent + ")")
		return b.String()
	}
	return ""
}
