package phpjson

import (
	"encoding/json"
	"os"
	"os/exec"
	"testing"
)

func phpBinary() string {
	if php := os.Getenv("PICO_TEST_PHP"); php != "" {
		return php
	}
	return "php"
}

// documents cover what composer.json and auth.json hold, plus the PHP conversions that change shape:
// numeric keys, empty objects, duplicate keys, big numbers and escapes.
var documents = []string{
	`{}`,
	`[]`,
	`{"a":{}}`,
	`{"0":"x","1":"y"}`,
	`{"1":"x","0":"y"}`,
	`{"01":"x","-0":"y","-1":"z","9223372036854775807":1,"9223372036854775808":2}`,
	`{"a":1,"b":2,"a":3}`,
	`{"name":"a/b","require":{"php":">=8.1","ext-json":"*"},"extra":{"x":1.50,"y":1e2,"z":-0,"w":-0.0,"big":123456789012345678901}}`,
	`{"s":"slash / and \\ backslash, \"quotes\", tab\t, nl\n, unicode é 漢 😀,   \u0001"}`,
	`{"repositories":[{"type":"vcs","url":"https://example.org/x.git"},{"packagist.org":false}]}`,
	`[1,[2,[3,{}]],null,true,false,0.1,1e22,1e-7]`,
	`{"":"empty key","nested":{"":{"":[]}}}`,
	`{"s":"\u2028\u2029\ufffd/x"}`,
	`"top level string"`,
	`12`,
	` {"spaced" : [ 1 , 2 ] } `,
}

type phpResult struct {
	OK      bool   `json:"ok"`
	Compact string `json:"compact"`
	Pretty  string `json:"pretty"`
	Slashes string `json:"slashes"`
	Unicode string `json:"unicode"`
}

func TestDecodeEncodeMatchesPHP(t *testing.T) {
	invalid := []string{``, `   `, `{`, `{"a":1,}`, `[1,]`, `{'a':1}`, `{"a":01}`, "{\"a\":\"\x01\"}", `"\ud800"`, `{"a":1} x`, `NaN`}
	inputs := append(append([]string{}, documents...), invalid...)
	script := `$out = [];
		foreach (json_decode($argv[1], true) as $doc) {
			foreach ([true, false] as $assoc) {
				$v = json_decode($doc, $assoc);
				$ok = !($v === null && json_last_error() !== JSON_ERROR_NONE);
				$out[] = ['ok' => $ok,
					'compact' => $ok ? json_encode($v) : '',
					'pretty' => $ok ? json_encode($v, JSON_UNESCAPED_SLASHES | JSON_PRETTY_PRINT | JSON_UNESCAPED_UNICODE) : '',
					'slashes' => $ok ? json_encode($v, JSON_UNESCAPED_SLASHES) : '',
					'unicode' => $ok ? json_encode($v, JSON_UNESCAPED_UNICODE | JSON_PRETTY_PRINT) : ''];
			}
		}
		echo json_encode($out);`
	encodedInputs, _ := json.Marshal(inputs)
	output, err := exec.CommandContext(t.Context(), phpBinary(), "-r", script, string(encodedInputs)).Output() // #nosec G204 -- PHP comes from the test environment.
	if err != nil {
		t.Fatal(err)
	}
	var want []phpResult
	if err := json.Unmarshal(output, &want); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	i := 0
	for _, doc := range inputs {
		for _, assoc := range []bool{true, false} {
			w := want[i]
			i++
			v, err := DecodeString(doc, assoc)
			if (err == nil) != w.OK {
				t.Errorf("Decode(%q, %v): error %v, PHP ok %v", doc, assoc, err, w.OK)
				continue
			}
			if err != nil {
				continue
			}
			for _, c := range []struct {
				name  string
				flags Flags
				want  string
			}{
				{"compact", 0, w.Compact},
				{"pretty", ComposerFlags, w.Pretty},
				{"slashes", UnescapedSlashes, w.Slashes},
				{"unicode", UnescapedUnicode | PrettyPrint, w.Unicode},
			} {
				got, err := Encode(v, c.flags)
				if err != nil || got != c.want {
					t.Errorf("%s encode of %q (assoc %v):\n got  %q (%v)\n want %q", c.name, doc, assoc, got, err, c.want)
				}
			}
		}
	}
}

func TestFloatStringMatchesPHP(t *testing.T) {
	floats := []float64{0.1, 1, 1.5, -2.25, 1e14, 1e15, 1e16, 1e17, 0.0001, 0.00001, 1.0 / 3, 123456789.123456789, 1e300}
	encoded, _ := json.Marshal(floats)
	script := `$out = []; foreach (json_decode($argv[1]) as $f) { $f = (float) $f; $out[] = [(string) $f, json_encode($f)]; } echo json_encode($out);`
	output, err := exec.CommandContext(t.Context(), phpBinary(), "-r", script, string(encoded)).Output() // #nosec G204 -- PHP comes from the test environment.
	if err != nil {
		t.Fatal(err)
	}
	var want [][2]string
	if err := json.Unmarshal(output, &want); err != nil {
		t.Fatal(err)
	}
	for i, f := range floats {
		if got := ToString(f); got != want[i][0] {
			t.Errorf("(string) %v = %q, PHP %q", f, got, want[i][0])
		}
		if got := MustEncode(f, 0); got != want[i][1] {
			t.Errorf("json_encode(%v) = %q, PHP %q", f, got, want[i][1])
		}
	}
}

func TestToIntMatchesPHP(t *testing.T) {
	strs := []string{"1e30", "-1e30", "1e999", "99999999999999999999", "-99999999999999999999", "9223372036854775807",
		"9223372036854775808", " 12 ", "\n+5", "1.5", "-1.9", "12abc", "1e3", " 1e3x", "1e", "1e+", ".5", "-.5e1", "abc", "", "0x1A", "-", "007"}
	floats := []float64{1e30, -1e30, 1.8446744073709552e19, 9.3e18, -9.3e18, 1e19, 2.5, -2.5}
	encodedStrs, _ := json.Marshal(strs)
	encodedFloats, _ := json.Marshal(floats)
	script := `$out = [[], []];
		foreach (json_decode($argv[1]) as $s) { $out[0][] = (int) $s; }
		foreach (json_decode($argv[2]) as $f) { $out[1][] = (int) (float) $f; }
		echo json_encode($out);`
	output, err := exec.CommandContext(t.Context(), phpBinary(), "-d", "error_reporting=0", "-r", script, string(encodedStrs), string(encodedFloats)).Output() // #nosec G204 -- PHP comes from the test environment.
	if err != nil {
		t.Fatal(err)
	}
	var want [2][]int64
	if err := json.Unmarshal(output, &want); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	for i, s := range strs {
		if got := ToInt(s); got != want[0][i] {
			t.Errorf("ToInt(%q) = %d, PHP %d", s, got, want[0][i])
		}
	}
	for i, f := range floats {
		if got := ToInt(f); got != want[1][i] {
			t.Errorf("ToInt(%v) = %d, PHP %d", f, got, want[1][i])
		}
	}
}

// Expectations from PHP 8.5's is_numeric.
func TestIsNumericMatchesPHP(t *testing.T) {
	for s, want := range map[string]bool{
		"0": true, "0 ": true, "0\n": true, " 0": true, "1.5e3": true, ".5": true, "+0": true,
		"nan": false, "inf": false, "0x1p4": false, "": false, "abc": false, "1e": false,
	} {
		if got := IsNumeric(s); got != want {
			t.Errorf("IsNumeric(%q) = %v, want %v", s, got, want)
		}
	}
}
