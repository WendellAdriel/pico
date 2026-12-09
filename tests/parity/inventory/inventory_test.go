package inventory

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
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

var testName = regexp.MustCompile(`\bTest[A-Z]\w*`)

// TestDoneRowsNameTheirEvidence keeps the Phase 12 exit gate honest: every done command, alias and option
// links a parity case or names the Go test that covers it, and every test a row names exists.
func TestDoneRowsNameTheirEvidence(t *testing.T) {
	root, _, err := Pinned()
	if err != nil {
		t.Fatal(err)
	}
	tests := map[string]bool{}
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && path != root && (strings.HasPrefix(entry.Name(), ".") || entry.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		source, err := os.ReadFile(path) // #nosec G304 G122 -- the repository's own test files.
		if err != nil {
			return err
		}
		for _, match := range regexp.MustCompile(`(?m)^func (Test\w+)\(`).FindAllSubmatch(source, -1) {
			tests[string(match[1])] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := Load(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, area := range Areas {
		for _, row := range rows[area] {
			named := testName.FindAllString(row.Notes, -1)
			for _, name := range named {
				if !tests[name] {
					t.Errorf("%s %q names %s, which does not exist", area, row.Name, name)
				}
			}
			evidenced := area == "commands" || area == "command-aliases" || area == "command-options"
			if evidenced && row.Status == "done" && len(row.Cases) == 0 && len(named) == 0 {
				t.Errorf("%s %q is done but links no case and names no test", area, row.Name)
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
	differences, err := LoadDifferences(".")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"compatibility.md": CompatibilityPage(pin, rows, differences),
		"differences.md":   DifferencesPage(pin, differences),
	} {
		page, err := os.ReadFile(filepath.Join(root, "docs", name))
		if err != nil {
			t.Fatal(err)
		}
		if string(page) != want {
			t.Errorf("docs/%s is out of date (run: go run ./tests/parity/inventory/cmd/inventory docs)", name)
		}
	}
}

// finishedPhase is the last phase whose rows must all be built: Phase 12's exit gate.
const finishedPhase = 12

// TestFinishedPhasesHaveNoOpenRows is the exit gate of the finished phases: every row they own is done,
// internal, rejected in Composer, or moved to a later phase with an approved reason.
func TestFinishedPhasesHaveNoOpenRows(t *testing.T) {
	rows, err := Load(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, area := range Areas {
		for _, row := range rows[area] {
			if row.Phase <= finishedPhase && (row.Status == "missing" || row.Status == "partial") {
				t.Errorf("%s %q (phase %d) is %s", area, row.Name, row.Phase, row.Status)
			}
		}
	}
}
