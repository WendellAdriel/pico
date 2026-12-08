package phpjson

import (
	"iter"
	"slices"
	"strconv"
)

// Key is a PHP array key: an integer or a string. Strings that PHP treats as integers are stored as integers.
type Key struct {
	str   string
	num   int64
	isInt bool
}

// IntKey returns an integer key.
func IntKey(n int64) Key {
	return Key{num: n, isInt: true}
}

// StrKey returns the key PHP uses for s: a canonical decimal integer string becomes an integer key.
func StrKey(s string) Key {
	if n, ok := integerKey(s); ok {
		return IntKey(n)
	}
	return Key{str: s}
}

func integerKey(s string) (int64, bool) {
	if s == "" || len(s) > 20 || (s[0] == '0' && len(s) > 1) || s == "-0" || (s[0] == '-' && len(s) > 1 && s[1] == '0') {
		return 0, false
	}
	for i, c := range s {
		if (c < '0' || c > '9') && (c != '-' || i != 0) {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

// IsInt reports whether the key is an integer.
func (k Key) IsInt() bool {
	return k.isInt
}

// Int returns the integer value of an integer key.
func (k Key) Int() int64 {
	return k.num
}

// String returns the key as PHP converts it to a string.
func (k Key) String() string {
	if k.isInt {
		return strconv.FormatInt(k.num, 10)
	}
	return k.str
}

// Array is a PHP array, or a stdClass object when Object is set. Values are nil, bool, int64, float64,
// string or *Array.
type Array struct {
	// Object marks a stdClass or ArrayObject: json_encode always writes it as a JSON object.
	Object bool
	keys   []Key
	values []any
	index  map[Key]int
	next   int64
}

// indexThreshold is the size above which an array keeps a key index. Below it, a scan of the keys is
// faster than a map, and package metadata objects, with about 20 keys, stay below it.
const indexThreshold = 32

// NewArray returns an empty PHP array.
func NewArray() *Array {
	return &Array{}
}

// newList returns a list holding a copy of values under the keys 0 to n-1.
func newList(values []any) *Array {
	n := len(values)
	a := &Array{keys: make([]Key, n), values: append(make([]any, 0, n), values...), next: int64(n)}
	for i := range a.keys {
		a.keys[i] = IntKey(int64(i))
	}
	if n > indexThreshold {
		a.index = make(map[Key]int, n)
		for i, k := range a.keys {
			a.index[k] = i
		}
	}
	return a
}

// NewObject returns an empty stdClass object.
func NewObject() *Array {
	return &Array{Object: true}
}

// Pair returns an array holding value at key.
func Pair(key string, value any) *Array {
	a := NewArray()
	a.SetString(key, value)
	return a
}

// List returns a PHP list holding values.
func List(values ...any) *Array {
	a := NewArray()
	for _, v := range values {
		a.Append(v)
	}
	return a
}

// Len returns the number of elements.
func (a *Array) Len() int {
	if a == nil {
		return 0
	}
	return len(a.keys)
}

// Keys returns the keys in order.
func (a *Array) Keys() []Key {
	if a == nil {
		return nil
	}
	return slices.Clone(a.keys)
}

// All yields the keys and values in order without copying them. The loop must not change the array.
func (a *Array) All() iter.Seq2[Key, any] {
	return func(yield func(Key, any) bool) {
		if a == nil {
			return
		}
		for i, k := range a.keys {
			if !yield(k, a.values[i]) {
				return
			}
		}
	}
}

// Values returns the values in order.
func (a *Array) Values() []any {
	if a == nil {
		return nil
	}
	return a.values
}

// Get returns the value under key.
func (a *Array) Get(key Key) (any, bool) {
	if a == nil {
		return nil, false
	}
	i, ok := a.lookup(key)
	if !ok {
		return nil, false
	}
	return a.values[i], true
}

// GetString returns the value under a key given as a string, converted as PHP converts array keys.
func (a *Array) GetString(key string) (any, bool) {
	return a.Get(StrKey(key))
}

// StringList returns a PHP list holding values.
func StringList(values []string) *Array {
	a := NewArray()
	for _, v := range values {
		a.Append(v)
	}
	return a
}

// OrEmpty is a, or a new empty array when a is nil.
func OrEmpty(a *Array) *Array {
	if a == nil {
		return NewArray()
	}
	return a
}

// Value is $a[$key] ?? null: the value under a string key, or nil when the key or the array is
// missing.
func (a *Array) Value(key string) any {
	value, _ := a.GetString(key)
	return value
}

// Has reports whether key exists, as array_key_exists does.
func (a *Array) Has(key string) bool {
	_, ok := a.GetString(key)
	return ok
}

// Isset reports whether key exists and is not null, as isset does.
func (a *Array) Isset(key string) bool {
	v, ok := a.GetString(key)
	return ok && v != nil
}

func (a *Array) lookup(key Key) (int, bool) {
	if a.index == nil {
		for i, k := range a.keys {
			if k == key {
				return i, true
			}
		}
		return 0, false
	}
	i, ok := a.index[key]
	return i, ok
}

// Set assigns value under key. A new key goes last; an existing key keeps its position.
func (a *Array) Set(key Key, value any) {
	if i, ok := a.lookup(key); ok {
		a.values[i] = value
		return
	}
	a.keys = append(a.keys, key)
	a.values = append(a.values, value)
	if len(a.keys) > indexThreshold {
		if a.index == nil {
			a.index = make(map[Key]int, len(a.keys))
			for i, k := range a.keys {
				a.index[k] = i
			}
		} else {
			a.index[key] = len(a.keys) - 1
		}
	}
	if key.isInt && key.num >= a.next {
		a.next = key.num + 1
	}
}

// SetString assigns value under a key given as a string.
func (a *Array) SetString(key string, value any) {
	a.Set(StrKey(key), value)
}

// Append adds value with the next integer key, as $a[] = $value does.
func (a *Array) Append(value any) {
	a.Set(IntKey(a.next), value)
}

// Delete removes key, as unset does. The next integer key is not lowered.
func (a *Array) Delete(key Key) {
	i, ok := a.lookup(key)
	if !ok {
		return
	}
	a.keys = append(a.keys[:i:i], a.keys[i+1:]...)
	a.values = append(a.values[:i:i], a.values[i+1:]...)
	if a.index != nil {
		a.index = make(map[Key]int, len(a.keys))
		for j, k := range a.keys {
			a.index[k] = j
		}
	}
}

// DeleteString removes a key given as a string.
func (a *Array) DeleteString(key string) {
	a.Delete(StrKey(key))
}

// IsList reports whether the keys are 0..n-1 in order, as array_is_list does.
func (a *Array) IsList() bool {
	for i, k := range a.Keys() {
		if !k.isInt || k.num != int64(i) {
			return false
		}
	}
	return true
}

// Clone copies the array and its nested arrays, as PHP's copy-on-assign does for arrays. Objects are
// handles in PHP, so nested objects are shared, not copied.
func (a *Array) Clone() *Array {
	if a == nil {
		return nil
	}
	c := &Array{Object: a.Object, keys: append([]Key(nil), a.keys...), values: make([]any, len(a.values)), next: a.next}
	for i, v := range a.values {
		if nested, ok := v.(*Array); ok && !nested.Object {
			v = nested.Clone()
		}
		c.values[i] = v
	}
	if a.index != nil {
		c.index = make(map[Key]int, len(a.index))
		for k, i := range a.index {
			c.index[k] = i
		}
	}
	return c
}

// ShallowClone copies only the top level and shares nested arrays, so callers must not change those.
func (a *Array) ShallowClone() *Array {
	return a.ShallowCloneWithRoom(0)
}

// ShallowCloneWithRoom is ShallowClone with capacity for extra additional keys, so adding them does not copy the
// keys and values again.
func (a *Array) ShallowCloneWithRoom(extra int) *Array {
	if a == nil {
		return nil
	}
	c := &Array{Object: a.Object, next: a.next}
	if size := len(a.keys) + extra; size > 0 {
		c.keys = append(make([]Key, 0, size), a.keys...)
		c.values = append(make([]any, 0, size), a.values...)
	}
	if a.index != nil {
		c.index = make(map[Key]int, len(a.index))
		for k, i := range a.index {
			c.index[k] = i
		}
	}
	return c
}

// DeepClone copies the array and everything in it, objects included.
func (a *Array) DeepClone() *Array {
	if a == nil {
		return nil
	}
	c := a.Clone()
	for i, v := range c.values {
		if nested, ok := v.(*Array); ok {
			c.values[i] = nested.DeepClone()
		}
	}
	return c
}

// ToArray converts an object to an array, as (array) $object does. An array is returned as is.
func (a *Array) ToArray() *Array {
	if !a.Object {
		return a
	}
	c := a.Clone()
	c.Object = false
	return c
}

// ArrayValues returns the values as a list, as array_values does.
func (a *Array) ArrayValues() *Array {
	return List(a.Values()...)
}

// Merge returns array_merge(a, others...): string keys are overwritten, integer keys renumbered.
func Merge(arrays ...*Array) *Array {
	out := NewArray()
	for _, a := range arrays {
		for i, k := range a.Keys() {
			if k.isInt {
				out.Append(a.values[i])
			} else {
				out.Set(k, a.values[i])
			}
		}
	}
	return out
}

// Union returns a + b: b's elements are added only for keys a does not have.
func Union(a, b *Array) *Array {
	out := a.Clone()
	if out == nil {
		out = NewArray()
	}
	for i, k := range b.Keys() {
		if _, ok := out.lookup(k); !ok {
			out.Set(k, b.values[i])
		}
	}
	return out
}

// Unique returns array_unique(a): the first of equal string values is kept, with its key.
func Unique(a *Array) *Array {
	out := NewArray()
	seen := map[string]bool{}
	for i, k := range a.Keys() {
		s := ToString(a.values[i])
		if seen[s] {
			continue
		}
		seen[s] = true
		out.Set(k, a.values[i])
	}
	out.next = a.next
	return out
}

// Truthy reports whether PHP treats v as true.
func Truthy(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case bool:
		return v
	case int64:
		return v != 0
	case float64:
		return v != 0
	case string:
		return v != "" && v != "0"
	case *Array:
		return v.Object || v.Len() > 0
	}
	return true
}

// ToString converts a scalar as PHP's string conversion does. Arrays become "Array".
func ToString(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case bool:
		if v {
			return "1"
		}
		return ""
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return FormatFloatString(v)
	case string:
		return v
	}
	return "Array"
}

// Path returns the value at a chain of string keys, or nil when any step is missing or not an array.
func Path(v any, keys ...string) any {
	for _, k := range keys {
		a, ok := v.(*Array)
		if !ok {
			return nil
		}
		v, _ = a.GetString(k)
	}
	return v
}

// Equal reports whether a and b are identical as PHP's === compares them.
func Equal(a, b any) bool {
	switch a := a.(type) {
	case *Array:
		b, ok := b.(*Array)
		if !ok || a.Object != b.Object || a.Len() != b.Len() {
			return false
		}
		if a.Object {
			return a == b
		}
		for i, k := range a.keys {
			if b.keys[i] != k || !Equal(a.values[i], b.values[i]) {
				return false
			}
		}
		return true
	default:
		return a == b
	}
}
