package packages

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// ksort returns a copy of a with its keys in the order PHP 8's ksort gives them, for keys PHP orders
// consistently; mixing strings like " 2" and "1e3" makes PHP's order depend on its sort algorithm.
func ksort(a *phpjson.Array) *phpjson.Array {
	keys := slices.Clone(a.Keys())
	slices.SortStableFunc(keys, func(x, y phpjson.Key) int { return compareKeys(x, y) })
	sorted := phpjson.NewArray()
	for _, key := range keys {
		value, _ := a.Get(key)
		sorted.Set(key, value)
	}
	return sorted
}

// sortValues is PHP's sort of string values: a new list in PHP 8 comparison order.
func sortValues(a *phpjson.Array) *phpjson.Array {
	values := slices.Clone(a.Values())
	slices.SortStableFunc(values, func(x, y any) int {
		return CompareStrings(phpjson.ToString(x), phpjson.ToString(y))
	})
	return phpjson.List(values...)
}

func compareKeys(x, y phpjson.Key) int {
	switch {
	case x.IsInt() && y.IsInt():
		return cmp.Compare(x.Int(), y.Int())
	case x.IsInt():
		if _, ok := numeric(y.String()); ok {
			return CompareStrings(x.String(), y.String())
		}
		return strings.Compare(x.String(), y.String())
	case y.IsInt():
		return -compareKeys(y, x)
	}
	return CompareStrings(x.String(), y.String())
}

// CompareStrings is PHP 8's == ordering for two strings: numeric strings compare as numbers.
func CompareStrings(x, y string) int {
	nx, xok := numeric(x)
	ny, yok := numeric(y)
	if !xok || !yok {
		return strings.Compare(x, y)
	}
	ix, xerr := strconv.ParseInt(nx, 10, 64)
	iy, yerr := strconv.ParseInt(ny, 10, 64)
	if xerr == nil && yerr == nil {
		return cmp.Compare(ix, iy)
	}
	fx, _ := strconv.ParseFloat(nx, 64)
	fy, _ := strconv.ParseFloat(ny, 64)
	return cmp.Compare(fx, fy)
}

var numericString = lazyregexp.New(`^[ \t\n\r\v\f]*([+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?)[ \t\n\r\v\f]*$`)

// IsNumeric is PHP 8's is_numeric for strings.
func IsNumeric(s string) bool {
	_, ok := numeric(s)
	return ok
}

// numeric returns the number in a PHP numeric string, without the whitespace around it.
func numeric(s string) (string, bool) {
	m := numericString.FindStringSubmatch(s)
	if m == nil {
		return "", false
	}
	return m[1], true
}
