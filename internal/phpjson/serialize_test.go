package phpjson

import (
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

func TestSerializeMatchesPHP(t *testing.T) {
	inputs := []string{
		`null`, `true`, `false`, `0`, `-12`, `1.5`, `1.0`, `0.1`, `1e25`, `-2.5e-7`, `""`, `"héllo \"q\""`,
		`[]`, `{}`, `[1,"a",null]`, `{"symlink":true,"relative":false,"versions":{"a/b":"1.0"},"5":"x","reference":"none"}`,
		`{"a":{"b":[1.25,{"c":false}]}}`,
	}
	var want []string
	testphp.Composer(t, `
$out = [];
foreach ($input as $json) { $out[] = serialize(json_decode($json, true)); }
echo json_encode($out);
`, inputs, &want)
	for i, input := range inputs {
		v, err := DecodeString(input, true)
		if err != nil {
			t.Fatal(err)
		}
		if got := Serialize(v); got != want[i] {
			t.Errorf("Serialize(%s) = %q, PHP %q", input, got, want[i])
		}
	}
}
