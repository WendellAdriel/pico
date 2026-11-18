package phpjson

import "testing"

// A repeated key keeps its first position and its last value, as json_decode does.
func TestParseKeepsTheLastDuplicate(t *testing.T) {
	v, err := Parse([]byte(`{"a":1,"b":2,"a":3}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(EncodePHPArray(v)); got != `{"a":3,"b":2}` {
		t.Errorf("got %s", got)
	}
}
