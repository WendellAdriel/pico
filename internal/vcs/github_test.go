package vcs

import (
	"testing"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/testphp"
)

func TestGitHubHelpersMatchPHP(t *testing.T) {
	inputs := []string{"", "aGVsbG8=", "aGVs\nbG8=\n", "a", "ab", "abc", "a=b=c", "!!aGVsbG8!!", "aGVsbG8gd29ybGQ", "////", "x/y/", "/", "a//b//", "no-slash",
		"aGVsbG8", "aGVsbA==", "aGVsbA=", "aGVsbA===", "aGVs bG8\t=\r", "aG=Vs", "YQ==YQ==", "\v", "aGVsbG8=="}
	var want struct {
		Decoded  []string `json:"decoded"`
		Strict   []any    `json:"strict"`
		Basename []string `json:"basename"`
	}
	testphp.Composer(t, `echo json_encode(['decoded' => array_map(fn ($s) => bin2hex(base64_decode($s)), $input), 'strict' => array_map(fn ($s) => ($d = base64_decode($s, true)) === false ? false : bin2hex($d), $input), 'basename' => array_map('basename', $input)]);`, inputs, &want)
	for i, in := range inputs {
		if got := hexOf(base64Decode(in)); got != want.Decoded[i] {
			t.Errorf("base64Decode(%q) = %s, PHP %s", in, got, want.Decoded[i])
		}
		var strict any = false
		if decoded, ok := base64DecodeStrict(in); ok {
			strict = hexOf(decoded)
		}
		if strict != want.Strict[i] {
			t.Errorf("base64DecodeStrict(%q) = %v, PHP %v", in, strict, want.Strict[i])
		}
		if got := fsutil.Basename(in); got != want.Basename[i] {
			t.Errorf("fsutil.Basename(%q) = %q, PHP %q", in, got, want.Basename[i])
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
