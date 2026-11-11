package phpurl

import (
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

func TestRawURLEncodingMatchesPHP(t *testing.T) {
	inputs := []string{"", "abc", "a b+c", "~user-name_1.2", "p@ss:w/rd?#&=", "%41%4", "%zz%", "é€\x00", "%2", "100%", "%41%42"}
	var want struct {
		Encoded []string `json:"encoded"`
		Decoded []string `json:"decoded"`
		Form    []string `json:"form"`
	}
	testphp.Composer(t, `echo json_encode(['encoded' => array_map('rawurlencode', $input), 'decoded' => array_map(fn ($s) => bin2hex(rawurldecode($s)), $input), 'form' => array_map('urlencode', $input)]);`, inputs, &want)
	for i, in := range inputs {
		if got := URLEncode(in); got != want.Form[i] {
			t.Errorf("URLEncode(%q) = %q, PHP %q", in, got, want.Form[i])
		}
		if got := RawURLEncode(in); got != want.Encoded[i] {
			t.Errorf("RawURLEncode(%q) = %q, PHP %q", in, got, want.Encoded[i])
		}
		if got := RawURLDecode(in); hexOf(got) != want.Decoded[i] {
			t.Errorf("RawURLDecode(%q) = %x, PHP %s", in, got, want.Decoded[i])
		}
	}
}

func hexOf(s string) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, 2*len(s))
	for i := range len(s) {
		out = append(out, digits[s[i]>>4], digits[s[i]&15])
	}
	return string(out)
}
