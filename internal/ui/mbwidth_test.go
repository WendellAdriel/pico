package ui

import (
	"encoding/base64"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

// MBStrWidth and MBStrimWidth measure and cut text as mbstring does, which show uses for descriptions.
func TestMBWidthMatchesPHP(t *testing.T) {
	texts := []string{
		"", "plain ascii", "日本語の説明", "mixed 日本 text", "ｆｕｌｌｗｉｄｔｈ", "한국어", "é combining",
		"emoji 🎉 party", "tab\there", "bad \xff byte", "exactly ten", "日本語の説明がとても長いのでターミナルに収まらない",
	}
	widths := []int{3, 4, 5, 10, 11, 12, 20}
	encoded := make([]string, len(texts))
	for i, text := range texts {
		encoded[i] = base64.StdEncoding.EncodeToString([]byte(text))
	}
	var want struct {
		Widths  []int      `json:"widths"`
		Trimmed [][]string `json:"trimmed"`
	}
	testphp.Composer(t, `
		$out = ['widths' => [], 'trimmed' => []];
		foreach ($input['texts'] as $text) {
			$text = base64_decode($text);
			$out['widths'][] = mb_strwidth($text, 'UTF-8');
			$row = [];
			foreach ($input['widths'] as $width) {
				$row[] = base64_encode(mb_strimwidth($text, 0, $width, '...', 'UTF-8'));
			}
			$out['trimmed'][] = $row;
		}
		echo json_encode($out);
	`, map[string]any{"texts": encoded, "widths": widths}, &want)
	for i, text := range texts {
		if got := MBStrWidth(text); got != want.Widths[i] {
			t.Errorf("MBStrWidth(%q) = %d, PHP says %d", text, got, want.Widths[i])
		}
		for j, width := range widths {
			trimmed, _ := base64.StdEncoding.DecodeString(want.Trimmed[i][j])
			if got := MBStrimWidth(text, width, "..."); got != string(trimmed) {
				t.Errorf("MBStrimWidth(%q, %d) = %q, PHP says %q", text, width, got, trimmed)
			}
		}
	}
}
