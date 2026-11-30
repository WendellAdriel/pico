package packages

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpsort"
	"github.com/WendellAdriel/pico/internal/testphp"
)

func TestSortingMatchesPHP(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2)) // #nosec G404 -- seeded, repeatable test data.
	tokens := []string{"0", "00", "1", "9", "10", "007", "1.5", "1e3", " ", "a", "B", "_", "-", ".", "x", "remotes/", "1.x", " 2"}
	generate := func() string {
		var b strings.Builder
		for range rng.IntN(5) {
			b.WriteString(tokens[rng.IntN(len(tokens))])
		}
		return b.String()
	}
	var pairs [][2]string
	keys := phpjson.NewArray()
	// Link and suggest keys are package names, with the odd numeric key. PHP 8's comparison is not
	// transitive for strings like " 2" and "1e3", where ksort's result depends on its sort algorithm.
	names := []string{"php", "php-64bit", "ext-json", "ext-", "lib-icu", "a/b", "A/b", "vendor/pkg", "vendor/pkg-", "vendor/pkg_", "_x/y", "z/z", "%d", "1.5", "-%d", "pkg%d"}
	for i := range 2000 {
		pairs = append(pairs, [2]string{generate(), generate()})
		name := names[rng.IntN(len(names))]
		if strings.Contains(name, "%d") {
			name = fmt.Sprintf(name, rng.IntN(200))
		}
		keys.SetString(name, int64(i))
	}
	values := phpjson.List(pairs[0][0], pairs[1][0], "10", "9", "1e1", "a", "A", " 5", "5 ", "abc", "0.0", "-1")

	var out struct {
		Nat    []int  `json:"nat"`
		Ksort  string `json:"ksort"`
		Values string `json:"values"`
	}
	testphp.Composer(t, `
$nat = array();
foreach ($input['pairs'] as $pair) {
	$nat[] = max(-1, min(1, strnatcasecmp($pair[0], $pair[1])));
}
$keys = json_decode($input['keys'], true);
ksort($keys);
$values = json_decode($input['values'], true);
sort($values);
echo json_encode(array('nat' => $nat, 'ksort' => json_encode($keys), 'values' => json_encode($values)));
`, map[string]any{"pairs": pairs, "keys": phpjson.MustEncode(keys, 0), "values": phpjson.MustEncode(values, 0)}, &out)

	for i, pair := range pairs {
		if got := phpsort.Strnatcasecmp(pair[0], pair[1]); got != out.Nat[i] {
			t.Errorf("strnatcasecmp(%q, %q) = %d, want %d", pair[0], pair[1], got, out.Nat[i])
		}
	}
	if got := phpjson.MustEncode(KSort(keys), 0); got != out.Ksort {
		t.Errorf("ksort\n got %s\nwant %s", got, out.Ksort)
	}
	if got := phpjson.MustEncode(sortValues(values), 0); got != out.Values {
		t.Errorf("sort\n got %s\nwant %s", got, out.Values)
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
