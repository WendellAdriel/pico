package phpsort

import (
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

func TestStrnatcmpMatchesPHP(t *testing.T) {
	samples := []string{
		"", "0", "00", "1", "01", "001", "10", "2", "1.0", "1.0.0", "1.0.x-dev", "1.10.x-dev", "1.2.x-dev", "1.0.0-beta1",
		"1.0.0-beta10", "1.0.0-beta2", "dev-main", "dev-master", "9999999-dev", "^1.0", "^1.0 || ^2.0", "self.version",
		"a", "A", "a1", "a01", "a 1", "a  1", " a", "a0.5", "a0.25", "x2-g8", "x2-y7", "x2-y08", "x8-y8", "1.0.0.0", "*",
		"v1.0", "v1.10", "v1.9", "2.0.0+build", "0.1", "0.01", "0.001", "18446744073709551616", "18446744073709551615",
	}
	samples = append(samples, "B", "b1", "A_", "a_", "Z", "[", "`")
	var want [][][2]int
	testphp.Composer(t, `$out = []; foreach ($input as $a) { $row = []; foreach ($input as $b) { $row[] = [strnatcmp($a, $b), strnatcasecmp($a, $b)]; } $out[] = $row; } echo json_encode($out);`, samples, &want)
	for i, a := range samples {
		for j, b := range samples {
			if got := Strnatcmp(a, b); got != want[i][j][0] {
				t.Errorf("Strnatcmp(%q, %q) = %d, want %d", a, b, got, want[i][j][0])
			}
			if got := Strnatcasecmp(a, b); got != want[i][j][1] {
				t.Errorf("Strnatcasecmp(%q, %q) = %d, want %d", a, b, got, want[i][j][1])
			}
		}
	}
}
