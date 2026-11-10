package jsonlint

import (
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

var inputs = []string{
	`{"a": 1}`,
	``,
	`{`,
	`}`,
	`{"a": 1,}`,
	"{\n    \"name\": \"a/b\",\n    \"require\": {\n        \"php\": \">=8.1\",\n    }\n}\n",
	`{'a': 1}`,
	`{"a": 'b'}`,
	`{"a\q": 1}`,
	"{\"a\": \"line\nbreak\"}",
	`{"a": "unterminated}`,
	`{"a" 1}`,
	`{"a": 01}`,
	`{"a": 1.}`,
	`{"a": -}`,
	`{"a": 1e}`,
	`{"a": tru}`,
	`{"a": truex}`,
	`[1, 2`,
	`[1 2]`,
	`{"a": [1, 2,]}`,
	"\xEF\xBB\xBF{}",
	`// comment` + "\n{}",
	`{"a": 1} /* c */`,
	`{"a": 1} */`,
	`{"a": 1}}`,
	`{"a": 1} {"b": 2}`,
	"{\n\t\"a\": 1,\n\t\"b\": 2\n\t\"c\": 3\n}",
	`{"looooooooooooooooooooooooooooooooong key": "and a long value that keeps going", "x" "y"}`,
	`{"a": é}`,
	`{"a": "é", "b": x}`,
	"\n\n\n{\"a\":}",
	`{"a": 1, "a": 2}`,
	`{"a": null, "a": 2}`,
	`{"1": 1, "01": 2, "1": 3}`,
	`{"x": {"y": 1, "y": 2}}`,
	`{"ab": 1, "ab": 2}`,
}

func TestLintMatchesSeldJsonLint(t *testing.T) {
	type result struct {
		Message string `json:"message"`
		Line    any    `json:"line"`
	}
	var want [][]result
	testphp.Composer(t, `$out = [];
		foreach ($input as $json) {
			$row = [];
			foreach ([0, Seld\JsonLint\JsonParser::DETECT_KEY_CONFLICTS, Seld\JsonLint\JsonParser::DETECT_KEY_CONFLICTS | Seld\JsonLint\JsonParser::PARSE_TO_ASSOC] as $flags) {
				$e = (new Seld\JsonLint\JsonParser())->lint($json, $flags);
				$row[] = $e === null ? ['message' => '', 'line' => null] : ['message' => $e->getMessage(), 'line' => $e->getDetails()['line'] ?? null];
			}
			$out[] = $row;
		}
		echo json_encode($out);`, inputs, &want)
	for i, input := range inputs {
		for j, flags := range []Flags{0, DetectKeyConflicts, DetectKeyConflicts | ParseToAssoc} {
			got := Lint(input, flags)
			message := ""
			if got != nil {
				message = got.Message
			}
			if message != want[i][j].Message {
				t.Errorf("Lint(%q, %d):\n got  %q\n want %q", input, flags, message, want[i][j].Message)
				continue
			}
			if got != nil && want[i][j].Line != nil && float64(got.Line) != want[i][j].Line {
				t.Errorf("Lint(%q, %d) line %d, want %v", input, flags, got.Line, want[i][j].Line)
			}
		}
	}
}
