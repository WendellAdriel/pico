// Package jsonschema validates JSON documents against Composer's schema with the error messages and order
// of justinrainbow/json-schema 6.x, which Composer uses through JsonFile::validateJsonSchema. It covers the
// draft-04 keywords composer-schema.json uses.
package jsonschema

import (
	_ "embed"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/WendellAdriel/pico/internal/phpfilter"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// Mode selects the schema variant, as JsonFile's LAX_SCHEMA, STRICT_SCHEMA and AUTH_SCHEMA do.
type Mode int

const (
	// Lax is the schema as published.
	Lax Mode = iota
	// Strict also rejects unknown root keys and requires name and description.
	Strict
	// Auth validates against the schema of the config section.
	Auth
	// Lock validates a lock file against composer-lock-schema.json.
	Lock
)

//go:embed composer-schema.json
var composerSchema []byte

//go:embed composer-lock-schema.json
var lockSchema []byte

var (
	loadSchema     = sync.OnceValue(func() *phpjson.Array { return decodeSchema(composerSchema, "composer-schema.json") })
	loadLockSchema = sync.OnceValue(func() *phpjson.Array { return decodeSchema(lockSchema, "composer-lock-schema.json") })
)

func decodeSchema(data []byte, name string) *phpjson.Array {
	schema, err := phpjson.Decode(data, false)
	if err != nil {
		panic("jsonschema: embedded " + name + ": " + err.Error())
	}
	return schema.(*phpjson.Array)
}

// Validate checks data, decoded by phpjson without assoc, and returns the lines Composer lists under
// "does not match the expected JSON schema", or nil when data is valid.
func Validate(data any, mode Mode) []string {
	root := loadSchema()
	v := &validator{root: root}
	schema := any(root)
	switch mode {
	case Strict:
		strict := root.Clone()
		strict.SetString("additionalProperties", false)
		strict.SetString("required", phpjson.List("name", "description"))
		v.root = strict
		schema = strict
	case Auth:
		schema = v.resolvePointer("#/properties/config")
	case Lock:
		// Its "./composer-schema.json" references resolve to the root, the composer schema.
		schema = loadLockSchema()
	}
	var lines []string
	for _, e := range unique(v.check(data, schema, nil)) {
		property := e.property()
		if property != "" {
			property += " : "
		}
		lines = append(lines, property+e.message)
	}
	return lines
}

// undefined stands for a property the document does not have, like the library's UndefinedConstraint.
type undefined struct{}

type schemaError struct {
	path    []string
	message string
	// key identifies the error for array_unique: its pointer, constraint and parameters.
	key string
}

// property renders the path as the library does: numeric segments as [n], others as .name.
func (e schemaError) property() string {
	var b strings.Builder
	for _, segment := range e.path {
		if isNumeric(segment) {
			b.WriteString("[" + strconv.FormatInt(intval(segment), 10) + "]")
		} else {
			b.WriteString("." + segment)
		}
	}
	return strings.Trim(b.String(), ".")
}

func unique(errs []schemaError) []schemaError {
	seen := map[string]bool{}
	var out []schemaError
	for _, e := range errs {
		if seen[e.key] {
			continue
		}
		seen[e.key] = true
		out = append(out, e)
	}
	return out
}

func newError(path []string, constraint, message string, params ...any) schemaError {
	args := make([]string, len(params))
	for i, p := range params {
		args[i] = formatParam(p)
	}
	text := message
	for _, arg := range args {
		text = strings.Replace(text, "%s", arg, 1)
	}
	if text != "" && text[0] >= 'a' && text[0] <= 'z' {
		text = string(text[0]-'a'+'A') + text[1:]
	}
	return schemaError{
		path:    path,
		message: text,
		key:     strings.Join(path, "\x00") + "\x01" + constraint + "\x01" + strings.Join(args, "\x00"),
	}
}

// formatParam converts a message parameter as vsprintf does after the library's mapping: booleans through
// var_export, other scalars as strings, and arrays or objects as JSON.
func formatParam(p any) string {
	switch v := p.(type) {
	case bool:
		if v {
			return "true"
		}
		return "false"
	case *phpjson.Array:
		return phpjson.MustEncode(v, 0)
	}
	return phpjson.ToString(p)
}

func with(path []string, segment string) []string {
	if segment == "" {
		return path
	}
	out := make([]string, len(path), len(path)+1)
	copy(out, path)
	return append(out, segment)
}

type validator struct {
	root *phpjson.Array
}

// resolve follows $ref as SchemaStorage::resolveRefSchema does.
func (v *validator) resolve(schema any) any {
	obj, ok := schema.(*phpjson.Array)
	if !ok || !obj.Object {
		return schema
	}
	if ref, ok := obj.GetString("$ref"); ok {
		if s, ok := ref.(string); ok {
			return v.resolvePointer(s)
		}
	}
	return schema
}

func (v *validator) resolvePointer(ref string) any {
	_, fragment, _ := strings.Cut(ref, "#")
	var node any = v.root
	for segment := range strings.SplitSeq(strings.Trim(fragment, "/"), "/") {
		if segment == "" {
			continue
		}
		segment = strings.NewReplacer("~1", "/", "~0", "~").Replace(segment)
		obj, ok := node.(*phpjson.Array)
		if !ok {
			return nil
		}
		next, _ := obj.GetString(segment)
		node = v.resolve(next)
	}
	return node
}

func schemaGet(schema *phpjson.Array, key string) (any, bool) {
	value, ok := schema.GetString(key)
	return value, ok && value != nil
}

func isObject(value any) bool {
	a, ok := value.(*phpjson.Array)
	return ok && a.Object
}

func isList(value any) bool {
	a, ok := value.(*phpjson.Array)
	return ok && !a.Object
}

// check is UndefinedConstraint::check through checkUndefined: each call collects its own errors.
func (v *validator) check(value, schema any, path []string) []schemaError {
	s, ok := v.resolve(schema).(*phpjson.Array)
	if !ok || !s.Object {
		return nil
	}
	if _, missing := value.(undefined); missing {
		return nil
	}
	var errs []schemaError
	errs = v.checkCommon(errs, value, s, path)
	errs = v.checkOf(errs, value, s, path)
	return v.checkTypes(errs, value, s, path)
}

func (v *validator) checkCommon(errs []schemaError, value any, s *phpjson.Array, path []string) []schemaError {
	if obj, ok := value.(*phpjson.Array); ok && obj.Object {
		if required, ok := schemaGet(s, "required"); ok && isList(required) {
			for _, name := range required.(*phpjson.Array).Values() {
				key := phpjson.ToString(name)
				if !obj.Has(key) {
					errs = append(errs, newError(with(path, key), "required", "The property %s is required", key))
				}
			}
		}
	}
	errs = append(errs, checkType(value, s, path)...)
	if not, ok := schemaGet(s, "not"); ok {
		if len(v.check(value, not, path)) == 0 {
			errs = append(errs, newError(path, "not", "Matched a schema which it should not"))
		}
	}
	return errs
}

func (v *validator) checkOf(errs []schemaError, value any, s *phpjson.Array, path []string) []schemaError {
	if allOf, ok := schemaGet(s, "allOf"); ok {
		valid := true
		for _, sub := range values(allOf) {
			subErrs := v.check(value, sub, path)
			errs = append(errs, subErrs...)
			valid = valid && len(subErrs) == 0
		}
		if !valid {
			errs = append(errs, newError(path, "allOf", "Failed to match all schemas"))
		}
	}
	if anyOf, ok := schemaGet(s, "anyOf"); ok {
		start := errs
		valid := false
		for _, sub := range values(anyOf) {
			subErrs := v.check(value, sub, path)
			if len(subErrs) == 0 {
				valid = true
				break
			}
			errs = append(errs, subErrs...)
		}
		if valid {
			errs = start
		} else {
			errs = append(errs, newError(path, "anyOf", "Failed to match at least one schema"))
		}
	}
	if oneOf, ok := schemaGet(s, "oneOf"); ok {
		start := errs
		var all, last []schemaError
		matched := 0
		for _, sub := range values(oneOf) {
			last = v.check(value, sub, path)
			if len(last) == 0 {
				matched++
			}
			all = append(all, last...)
		}
		if matched == 1 {
			errs = start
		} else {
			// The library resets its errors for each branch, so the last branch's errors come first.
			errs = append(append(append(append([]schemaError{}, last...), all...), start...),
				newError(path, "oneOf", "Failed to match exactly one schema"))
		}
	}
	return errs
}

func values(v any) []any {
	if a, ok := v.(*phpjson.Array); ok {
		return a.Values()
	}
	return nil
}

func (v *validator) checkTypes(errs []schemaError, value any, s *phpjson.Array, path []string) []schemaError {
	if list, ok := value.(*phpjson.Array); ok && !list.Object {
		errs = v.checkArray(errs, list, s, path)
	}
	if obj, ok := value.(*phpjson.Array); ok && obj.Object {
		errs = v.checkObject(errs, obj, s, path)
	}
	if str, ok := value.(string); ok {
		errs = checkString(errs, str, s, path)
	}
	if isNumericValue(value) {
		errs = checkNumber(errs, value, s, path)
	}
	if enum, ok := schemaGet(s, "enum"); ok {
		errs = checkEnum(errs, value, enum, path)
	}
	return errs
}

func (v *validator) checkArray(errs []schemaError, list *phpjson.Array, s *phpjson.Array, path []string) []schemaError {
	if minItems, ok := schemaGet(s, "minItems"); ok && float64(list.Len()) < toFloat(minItems) {
		errs = append(errs, newError(path, "minItems", "There must be a minimum of %s items in the array, %s found",
			intval(phpjson.ToString(minItems)), int64(list.Len())))
	}
	if maxItems, ok := schemaGet(s, "maxItems"); ok && float64(list.Len()) > toFloat(maxItems) {
		errs = append(errs, newError(path, "maxItems", "There must be a maximum of %s items in the array, %s found",
			intval(phpjson.ToString(maxItems)), int64(list.Len())))
	}
	items, ok := schemaGet(s, "items")
	if !ok || !isObject(items) {
		return errs
	}
	for i, item := range list.Values() {
		errs = append(errs, v.check(item, items, with(path, strconv.Itoa(i)))...)
	}
	return errs
}

func (v *validator) checkObject(errs []schemaError, obj *phpjson.Array, s *phpjson.Array, path []string) []schemaError {
	properties, _ := schemaGet(s, "properties")
	propertySchemas, _ := properties.(*phpjson.Array)
	additional, hasAdditional := schemaGet(s, "additionalProperties")
	var matches []string
	if patterns, ok := schemaGet(s, "patternProperties"); ok {
		patternSchemas := patterns.(*phpjson.Array)
		for _, pattern := range patternSchemas.Keys() {
			sub, _ := patternSchemas.Get(pattern)
			match := compilePattern(pattern.String())
			for _, key := range obj.Keys() {
				name := key.String()
				if match(name) {
					matches = append(matches, name)
					item, _ := obj.Get(key)
					errs = append(errs, v.check(item, sub, with(path, name))...)
				}
			}
		}
	}
	if propertySchemas != nil {
		for _, key := range propertySchemas.Keys() {
			name := key.String()
			var item any = undefined{}
			if obj.Has(name) {
				item, _ = obj.GetString(name)
			}
			definition, _ := propertySchemas.Get(key)
			if isObject(definition) {
				errs = append(errs, v.check(item, definition, with(path, name))...)
			}
		}
	}
	errs = checkPropertyCount(errs, obj, s, path)
	for _, key := range obj.Keys() {
		name := key.String()
		item, _ := obj.Get(key)
		var definition any
		if propertySchemas != nil {
			definition, _ = propertySchemas.GetString(name)
		}
		matched := containsLoose(matches, name)
		if !matched && hasAdditional && additional == false && name != "$schema" && definition == nil {
			errs = append(errs, newError(path, "additionalProp",
				"The property %s is not defined and the definition does not allow additional properties", name))
		}
		if !matched && hasAdditional && isObject(additional) && definition == nil {
			errs = append(errs, v.check(item, additional, with(path, name))...)
		}
		if def, ok := definition.(*phpjson.Array); ok && isObject(item) {
			errs = checkPropertyCount(errs, item.(*phpjson.Array), def, path)
		}
	}
	return errs
}

// checkPropertyCount is validateMinMaxConstraint. The library also runs it on each object property against
// that property's definition, reporting at the parent's path.
func checkPropertyCount(errs []schemaError, obj, definition *phpjson.Array, path []string) []schemaError {
	count := int64(obj.Len())
	if limit, ok := schemaGet(definition, "minProperties"); ok {
		if n, ok := limit.(int64); ok && count < max(0, n) {
			errs = append(errs, newError(path, "minProperties", "Must contain a minimum of %s properties", n))
		}
	}
	if limit, ok := schemaGet(definition, "maxProperties"); ok {
		if n, ok := limit.(int64); ok && count > max(0, n) {
			errs = append(errs, newError(path, "maxProperties", "Must contain no more than %s properties", n))
		}
	}
	return errs
}

// containsLoose is in_array without strict mode on strings: numeric strings compare as numbers.
func containsLoose(list []string, s string) bool {
	for _, item := range list {
		if item == s || (isNumeric(item) && isNumeric(s) && toFloat(item) == toFloat(s)) {
			return true
		}
	}
	return false
}

var typeWording = map[string]string{
	"integer": "an integer",
	"number":  "a number",
	"boolean": "a boolean",
	"object":  "an object",
	"array":   "an array",
	"string":  "a string",
	"null":    "a null",
}

func checkType(value any, s *phpjson.Array, path []string) []schemaError {
	typ, ok := schemaGet(s, "type")
	if !ok {
		return nil
	}
	var wording []string
	valid := false
	if list, ok := typ.(*phpjson.Array); ok && !list.Object {
		for _, t := range list.Values() {
			if valid {
				break
			}
			name := phpjson.ToString(t)
			wording = append(wording, typeWording[name])
			valid = isType(value, name)
		}
	} else {
		name := phpjson.ToString(typ)
		valid = isType(value, name)
		wording = append(wording, typeWording[name])
	}
	if valid {
		return nil
	}
	return []schemaError{newError(path, "type", "%s value found, but %s is required", gettype(value), implodeOr(wording))}
}

func implodeOr(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, ", ")
	}
	return strings.Join(words[:len(words)-1], ", ") + " or " + words[len(words)-1]
}

func isType(value any, name string) bool {
	switch name {
	case "", "any":
		return true
	case "object":
		return isObject(value)
	case "array":
		return isList(value)
	case "integer":
		_, ok := value.(int64)
		return ok
	case "number":
		switch value.(type) {
		case int64, float64:
			return true
		}
		return false
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "null":
		return value == nil
	}
	return false
}

func gettype(value any) string {
	switch v := value.(type) {
	case nil:
		return "NULL"
	case bool:
		return "boolean"
	case int64:
		return "integer"
	case float64:
		return "double"
	case string:
		return "string"
	case *phpjson.Array:
		if v.Object {
			return "object"
		}
		return "array"
	}
	return "unknown type"
}

func checkString(errs []schemaError, s string, schema *phpjson.Array, path []string) []schemaError {
	if pattern, ok := schemaGet(schema, "pattern"); ok {
		p := phpjson.ToString(pattern)
		if !compilePattern(p)(s) {
			errs = append(errs, newError(path, "pattern", "Does not match the regex pattern %s", p))
		}
	}
	return checkFormat(errs, s, schema, path)
}

func checkNumber(errs []schemaError, value any, schema *phpjson.Array, path []string) []schemaError {
	n := toFloat(value)
	if minimum, ok := schemaGet(schema, "minimum"); ok && n < toFloat(minimum) {
		errs = append(errs, newError(path, "minimum", "Must have a minimum value greater than or equal to %s", minimum))
	}
	if maximum, ok := schemaGet(schema, "maximum"); ok && n > toFloat(maximum) {
		errs = append(errs, newError(path, "maximum", "Must have a maximum value less than or equal to %s", maximum))
	}
	return checkFormat(errs, value, schema, path)
}

func checkFormat(errs []schemaError, value any, schema *phpjson.Array, path []string) []schemaError {
	format, ok := schemaGet(schema, "format")
	if !ok {
		return errs
	}
	s, isString := value.(string)
	if !isString {
		return errs
	}
	switch format {
	case "email":
		if !phpfilter.ValidEmail(s, true) {
			errs = append(errs, newError(path, "emailFormat", "Invalid email", format))
		}
	case "uri":
		if !validURI(s) {
			errs = append(errs, newError(path, "urlFormat", "Invalid URL format", format))
		}
	}
	return errs
}

func checkEnum(errs []schemaError, value, enum any, path []string) []schemaError {
	for _, candidate := range values(enum) {
		if gettype(value) == gettype(candidate) && deepEqual(value, candidate) {
			return errs
		}
		if isNumericValue(value) && isNumericValue(candidate) && toFloat(value) == toFloat(candidate) {
			return errs
		}
	}
	return append(errs, newError(path, "enum", "Does not have a value in the enumeration %s", enum))
}

// deepEqual is the library's DeepComparer::isEqual.
func deepEqual(left, right any) bool {
	if left == nil && right == nil {
		return true
	}
	leftArray, leftIsArray := left.(*phpjson.Array)
	rightArray, rightIsArray := right.(*phpjson.Array)
	if !leftIsArray && !rightIsArray {
		if left == nil || right == nil {
			return false
		}
		if isNumber(left) && isNumber(right) {
			return toFloat(left) == toFloat(right)
		}
		return left == right
	}
	if !leftIsArray || !rightIsArray || leftArray.Object != rightArray.Object || leftArray.Len() != rightArray.Len() {
		return false
	}
	for _, key := range leftArray.Keys() {
		l, _ := leftArray.Get(key)
		r, ok := rightArray.Get(key)
		if !ok || !deepEqual(l, r) {
			return false
		}
	}
	return true
}

func isNumber(v any) bool {
	switch v.(type) {
	case int64, float64:
		return true
	}
	return false
}

// isNumericValue is PHP's is_numeric.
func isNumericValue(v any) bool {
	switch x := v.(type) {
	case int64, float64:
		return true
	case string:
		return isNumeric(x)
	}
	return false
}

// isNumeric reports whether s is a PHP 8 numeric string: optional surrounding whitespace around an
// integer or decimal number with an optional exponent.
func isNumeric(s string) bool {
	trimmed := strings.Trim(s, " \t\n\r\v\f")
	if trimmed == "" {
		return false
	}
	i := 0
	if trimmed[0] == '+' || trimmed[0] == '-' {
		i++
	}
	digits := 0
	for i < len(trimmed) && trimmed[i] >= '0' && trimmed[i] <= '9' {
		i++
		digits++
	}
	if i < len(trimmed) && trimmed[i] == '.' {
		i++
		for i < len(trimmed) && trimmed[i] >= '0' && trimmed[i] <= '9' {
			i++
			digits++
		}
	}
	if digits == 0 {
		return false
	}
	if i < len(trimmed) && (trimmed[i] == 'e' || trimmed[i] == 'E') {
		j := i + 1
		if j < len(trimmed) && (trimmed[j] == '+' || trimmed[j] == '-') {
			j++
		}
		start := j
		for j < len(trimmed) && trimmed[j] >= '0' && trimmed[j] <= '9' {
			j++
		}
		if j > start {
			i = j
		}
	}
	return i == len(trimmed)
}

func toFloat(v any) float64 {
	switch x := v.(type) {
	case int64:
		return float64(x)
	case float64:
		return x
	case string:
		f, _ := strconv.ParseFloat(strings.Trim(x, " \t\n\r\v\f"), 64)
		return f
	}
	return 0
}

// intval converts a numeric string to an integer as PHP's (int) cast does.
func intval(s string) int64 {
	trimmed := strings.Trim(s, " \t\n\r\v\f")
	if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		return n
	}
	return int64(toFloat(trimmed))
}

// ConfigAllowsObject reports whether the schema lists "object" among the types of config.<key>.
func ConfigAllowsObject(key string) bool {
	types := phpjson.Path(loadSchema(), "properties", "config", "properties", key, "type")
	if list, ok := types.(*phpjson.Array); ok {
		return slices.Contains(list.Values(), any("object"))
	}
	return types == "object"
}
