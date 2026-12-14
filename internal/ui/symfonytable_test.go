package ui

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

type tableCase struct {
	Headers    []string       `json:"headers"`
	Rows       [][]string     `json:"rows"`
	Horizontal bool           `json:"horizontal"`
	Widths     map[string]int `json:"widths"`
	MaxWidths  map[string]int `json:"maxWidths"`
}

const tableScript = `
use Symfony\Component\Console\Helper\Table;
use Symfony\Component\Console\Output\BufferedOutput;
$out = [];
foreach ($input as $c) {
	$output = new BufferedOutput(BufferedOutput::VERBOSITY_NORMAL, false);
	$table = new Table($output);
	$table->setHeaders($c['headers']);
	foreach ($c['rows'] as $row) {
		$table->addRow(Composer\IO\ConsoleIO::sanitize($row));
	}
	if ($c['horizontal']) {
		$table->setHorizontal();
	}
	foreach ($c['widths'] ?? [] as $column => $width) {
		$table->setColumnWidth((int) $column, $width);
	}
	foreach ($c['maxWidths'] ?? [] as $column => $width) {
		$table->setColumnMaxWidth((int) $column, $width);
	}
	$table->render();
	$out[] = $output->fetch();
}
echo json_encode($out);
`

// The table and its wrapping match Symfony's on an undecorated output.
func TestSymfonyTableMatchesSymfony(t *testing.T) {
	long := "A security vulnerability in the request parser lets an attacker smuggle headers through a crafted chunk extension that the proxy forwards unchanged"
	cases := []tableCase{
		{Headers: []string{"Package", "Severity", "Advisory ID", "CVE", "Title", "URL", "Affected versions", "Reported at"},
			Rows:       [][]string{{"acme/lib", "high", "<href=https://packagist.org/security-advisories/PKSA-1>PKSA-1</>", "NO CVE", Escape(long), "<href=https://example.org/a>https://example.org/a</>", ">=1.0,<1.1", "2024-01-01T00:00:00+00:00"}},
			Horizontal: true, Widths: map[string]int{"1": 80}, MaxWidths: map[string]int{"1": 80}},
		{Headers: []string{"Package", "URL"},
			Rows:       [][]string{{"a/b", "<href=" + Escape("https://example.org/"+strings.Repeat("x", 120)) + ">" + Escape("https://example.org/"+strings.Repeat("x", 120)) + "</>"}},
			Horizontal: true, Widths: map[string]int{"1": 80}, MaxWidths: map[string]int{"1": 80}},
		{Headers: []string{"Abandoned Package", "Suggested Replacement"},
			Rows: [][]string{{"<href=https://github.com/a/b>a/b</>", "none"}, {"c/d", "e/f"}}, Widths: map[string]int{"1": 80}, MaxWidths: map[string]int{"1": 80}},
		{Headers: []string{"Package", "Versions", "List", "URL", "Reason", "ID", "Source"},
			Rows:      [][]string{{"a/b", "*", "malware", "https://x", "This package was flagged for exfiltrating credentials from build servers during install", "", "S"}, {"c/d", "^1.0", "custom", "", "", "ID-1", ""}},
			MaxWidths: map[string]int{"4": 40}},
		{Headers: []string{"Name", "Note"}, Rows: [][]string{{"wide", "日本語のテキストがここに入ります日本語のテキストがここに入ります"}, {"slash", `ends with \`}, {"ctl", "bell\x07 and \x1b[31mred\x1b[0m"}},
			MaxWidths: map[string]int{"1": 20}},
		{Headers: []string{"K", "V"}, Rows: [][]string{{"x", strings.Repeat("word ", 30)}}, Horizontal: true, Widths: map[string]int{"1": 80}, MaxWidths: map[string]int{"1": 80}},
		{Headers: []string{"K", "V"}, Rows: [][]string{{"x", "<info>styled " + strings.Repeat("y", 90) + "</info> tail"}}, Horizontal: true, MaxWidths: map[string]int{"1": 30}},
	}
	var want []string
	testphp.Composer(t, tableScript, cases, &want)
	for i, c := range cases {
		table := SymfonyTable{Headers: c.Headers, Horizontal: c.Horizontal, ColumnWidths: map[int]int{}, ColumnMaxWidths: map[int]int{}}
		for _, row := range c.Rows {
			var sanitized []string
			for _, cell := range row {
				sanitized = append(sanitized, Sanitize(cell))
			}
			table.Rows = append(table.Rows, sanitized)
		}
		for column, width := range c.Widths {
			table.ColumnWidths[int(column[0]-'0')] = width
		}
		for column, width := range c.MaxWidths {
			table.ColumnMaxWidths[int(column[0]-'0')] = width
		}
		var lines []string
		for _, line := range table.Render() {
			lines = append(lines, Format(line, false))
		}
		if got := strings.Join(lines, "\n") + "\n"; got != want[i] {
			t.Errorf("case %d:\n got:\n%s\n want:\n%s", i, got, want[i])
		}
	}
}

// Sanitize drops what ConsoleIO::sanitize drops, byte for byte: escape sequences, C0 and C1 controls and
// DEL, keeping newlines and the backslash of escaped markup.
func TestSanitizeMatchesComposer(t *testing.T) {
	inputs := []string{
		"plain text", "Reading \x1B[2Jbranch\x08", "Reading \x1B]0;title\x07tag", "a\x1B]0;title\x1B\\b\x1B\\c",
		`a\` + "\x1B" + `<fg=nope\` + "\x1B" + `>b`, "a\x1B[" + `\<fg=nope` + "\x1B[1" + `\>b`, "a\x1B]\x1B" + `\<x` + "\x1B]\x1B" + `\>b`,
		"Hello\x1B\n[31mWorld\x1B\r\n[0m", "end\x1B", "\x1B[12", "\x1B[1;2", "\x1B[\\x", "\x1B]unterminated", "\x1B]across\nlines\x07",
		"esc\x1Bé", "del\x7Fhere", "nel\u0085c1\u009Fend\u00A0nbsp", "\x1C\x1D\x1E\x1F\x01\x09tab", "lone\rcr and\r\npair\r",
		"invalid \xff\xfe utf8", "cut \xe6\x97 three", "cut \xe6\x97", "cut \xf0\x9f\x98 four", "overlong \xc0\xaf", "surrogate \xed\xa0\x80", "\x1B[31mred\x1B[0m and \x1B(B charset", "日本\x1B語", `keep \<escaped\> markup`,
	}
	var want []string
	testphp.Composer(t, `
		$out = [];
		foreach ($input as $text) {
			$out[] = base64_encode(Composer\IO\ConsoleIO::sanitize(base64_decode($text)));
		}
		echo json_encode($out);
	`, encodeAll(inputs), &want)
	for i, input := range inputs {
		if got := base64.StdEncoding.EncodeToString([]byte(Sanitize(input))); got != want[i] {
			decoded, _ := base64.StdEncoding.DecodeString(want[i])
			t.Errorf("Sanitize(%q) = %q, want %q", input, Sanitize(input), decoded)
		}
	}
}

func encodeAll(texts []string) []string {
	encoded := make([]string, len(texts))
	for i, text := range texts {
		encoded[i] = base64.StdEncoding.EncodeToString([]byte(text))
	}
	return encoded
}
