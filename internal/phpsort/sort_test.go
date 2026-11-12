package phpsort

import (
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

// TestUsortMatchesPHP sorts with comparators that are not consistent orders, where only PHP's exact
// algorithm gives PHP's result.
func TestUsortMatchesPHP(t *testing.T) {
	type sortCase struct {
		Values []int   `json:"values"`
		Table  [][]int `json:"table"`
	}
	rng := rand.New(rand.NewPCG(1, 2)) // #nosec G404 -- seeded, repeatable test data.
	var cases []sortCase
	for _, n := range []int{0, 1, 2, 3, 4, 5, 6, 7, 15, 16, 17, 40, 1100} {
		for range 3 {
			// Few distinct values keep the comparison table small enough for PHP's default memory_limit.
			size := min(n+1, 64)
			values := make([]int, n)
			for i := range values {
				values[i] = rng.IntN(size)
			}
			table := make([][]int, size)
			for i := range table {
				table[i] = make([]int, size)
				for j := range table[i] {
					table[i][j] = rng.IntN(3) - 1
				}
			}
			cases = append(cases, sortCase{values, table})
		}
	}
	var want [][]int
	testphp.Composer(t, `$out = [];
		foreach ($input as $case) {
			$values = $case['values']; $table = $case['table'];
			usort($values, function ($a, $b) use ($table) { return $table[$a][$b]; });
			$out[] = $values;
		}
		echo json_encode($out);`, cases, &want)
	for i, c := range cases {
		got := slices.Clone(c.Values)
		Usort(got, func(a, b int) int { return c.Table[a][b] })
		if !slices.Equal(got, want[i]) {
			t.Errorf("case %d (%d values): got %v, PHP %v", i, len(got), got, want[i])
		}
	}
}

func TestUsortIsStableForTies(t *testing.T) {
	values := []string{"b1", "a1", "b2", "a2", "b3", "a3"}
	Usort(values, func(a, b string) int {
		switch {
		case a[0] < b[0]:
			return -1
		case a[0] > b[0]:
			return 1
		}
		return 0
	})
	if want := []string{"a1", "a2", "a3", "b1", "b2", "b3"}; !slices.Equal(values, want) {
		t.Fatalf("got %v, want %v", values, want)
	}
}
