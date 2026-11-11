package phpfilter

import (
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

func TestValidEmailMatchesPHP(t *testing.T) {
	inputs := []string{
		"a@b.co", "a.b@c.example", "\"q d\"@h.io", "ü@example.com", "a@exämple.com", "a@[127.0.0.1]", "a@[IPv6:::1]",
		"a@Kelvin.com", "a@b", "a@b.c1", "a..b@c.io", ".a@c.io", "a@-b.io", "a@b-.io", "x\xff@b.io", "a@b.io\n",
		strings.Repeat("a", 64) + "@b.io", strings.Repeat("a", 65) + "@b.io", "a@" + strings.Repeat("b", 64) + ".io",
	}
	rng := rand.New(rand.NewPCG(3, 9)) // #nosec G404 -- seeded, repeatable test data.
	tokens := []string{"a", "Z", "9", ".", "@", "\"", "\\", "-", "[", "]", "IPv6:", "::1", "127.0.0.1", "ü", "K", "\xc3", " ", "io", "xn--", "_", "+"}
	for range 4000 {
		var b strings.Builder
		for range 1 + rng.IntN(9) {
			b.WriteString(tokens[rng.IntN(len(tokens))])
		}
		inputs = append(inputs, b.String())
	}
	encoded := make([]string, len(inputs))
	for i, s := range inputs {
		encoded[i] = hexOf(s)
	}
	var want [][2]bool
	testphp.Composer(t, `
$out = [];
foreach ($input as $hex) {
	$s = hex2bin($hex);
	$out[] = [false !== filter_var($s, FILTER_VALIDATE_EMAIL), false !== filter_var($s, FILTER_VALIDATE_EMAIL, FILTER_FLAG_EMAIL_UNICODE)];
}
echo json_encode($out);
`, encoded, &want)
	for i, s := range inputs {
		if got := ValidEmail(s, false); got != want[i][0] {
			t.Errorf("ValidEmail(%q, false) = %v, PHP %v", s, got, want[i][0])
		}
		if got := ValidEmail(s, true); got != want[i][1] {
			t.Errorf("ValidEmail(%q, true) = %v, PHP %v", s, got, want[i][1])
		}
	}
}

func hexOf(s string) string {
	const digits = "0123456789abcdef"
	b := make([]byte, 0, len(s)*2)
	for i := range len(s) {
		b = append(b, digits[s[i]>>4], digits[s[i]&15])
	}
	return string(b)
}
