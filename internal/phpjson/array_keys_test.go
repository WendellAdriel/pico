package phpjson

import (
	"slices"
	"testing"
)

// Sorting the keys a caller got must not reorder the array, which would pair keys with other values.
func TestKeysReturnsACopy(t *testing.T) {
	a := NewArray()
	a.SetString("b", 1)
	a.SetString("a", 2)
	keys := a.Keys()
	slices.SortFunc(keys, func(x, y Key) int { return compareStrings(x.String(), y.String()) })
	if value, _ := a.GetString("b"); value != 1 {
		t.Fatalf("b is %v after sorting the keys", value)
	}
	if got := a.Keys(); got[0].String() != "b" {
		t.Fatalf("order changed: %v", got)
	}
}

func compareStrings(x, y string) int {
	switch {
	case x < y:
		return -1
	case x > y:
		return 1
	}
	return 0
}
