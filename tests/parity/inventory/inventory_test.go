package inventory

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/WendellAdriel/pico/tests/parity"
)

// TestInventoryCoversPinnedComposer fails when the pinned Composer has an item without a row,
// a row names an item Composer no longer has, or a row lacks a valid phase and status.
func TestInventoryCoversPinnedComposer(t *testing.T) {
	env, err := LoadEnvironment(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	items, err := Extract(context.Background(), env.PHP, env.Phar, env.ComposerSource, env.Pin.Commit, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rows, err := Load(".")
	if err != nil {
		t.Fatal(err)
	}

	for area, names := range Missing(items, rows) {
		t.Errorf("%s has no rows for %v (run: go run ./tests/parity/inventory/cmd/inventory sync)", area, names)
	}
	for area, names := range Stale(items, rows) {
		t.Errorf("%s rows no longer exist in Composer %s: %v", area, env.Pin.Version, names)
	}
	for area, areaRows := range rows {
		for _, row := range areaRows {
			if row.Phase < 0 || row.Phase > 16 {
				t.Errorf("%s %q has phase %d", area, row.Name, row.Phase)
			}
			if !slices.Contains(Statuses, row.Status) {
				t.Errorf("%s %q has status %q", area, row.Name, row.Status)
			}
		}
	}
}

func TestRowCasesExist(t *testing.T) {
	root, _, err := Pinned()
	if err != nil {
		t.Fatal(err)
	}
	cases, err := parity.LoadCases(filepath.Join(root, "tests", "parity", "testdata", "cases"))
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, len(cases))
	for i, c := range cases {
		ids[i] = c.ID
	}
	rows, err := Load(".")
	if err != nil {
		t.Fatal(err)
	}
	for area, areaRows := range rows {
		for _, row := range areaRows {
			for _, id := range row.Cases {
				if !slices.Contains(ids, id) {
					t.Errorf("%s %q links unknown case %q", area, row.Name, id)
				}
			}
		}
	}
}

func TestCompatibilityPageIsCurrent(t *testing.T) {
	root, pin, err := Pinned()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := Load(".")
	if err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile(filepath.Join(root, "docs", "compatibility.md"))
	if err != nil {
		t.Fatal(err)
	}
	differences, err := LoadDifferences(".")
	if err != nil {
		t.Fatal(err)
	}
	if string(page) != CompatibilityPage(pin, rows, differences) {
		t.Fatal("docs/compatibility.md is out of date (run: go run ./tests/parity/inventory/cmd/inventory docs)")
	}
}
