package phpjson

import (
	"strings"
	"testing"
)

// PHP rejects invalid UTF-8 before escaping, so json_encode cannot show this; WriteString writes each invalid
// byte as U+FFFD, raw when unescaped and as \ufffd otherwise.
func TestWriteStringReplacesEachInvalidByte(t *testing.T) {
	cases := []struct{ in, escaped, unescaped string }{
		{"a\xffb", `"a\ufffdb"`, "\"a\uFFFDb\""},
		{"\xe2\x80/", `"\ufffd\ufffd\/"`, "\"\uFFFD\uFFFD/\""},
		{"x\xf0\x9f\x98", `"x\ufffd\ufffd\ufffd"`, "\"x\uFFFD\uFFFD\uFFFD\""},
	}
	for _, c := range cases {
		for _, unescaped := range []bool{false, true} {
			want := c.escaped
			if unescaped {
				want = c.unescaped
			}
			var b strings.Builder
			WriteString(&b, c.in, unescaped)
			if b.String() != want {
				t.Errorf("WriteString(%q, unescaped %v) = %q, want %q", c.in, unescaped, b.String(), want)
			}
		}
	}
}
