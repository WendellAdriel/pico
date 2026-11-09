package store

import (
	"os"
	"testing"
)

// testDir is where the stores and projects are created. PICO_STORE_TEST_DIR points it at the filesystem under test.
func testDir(t *testing.T) string {
	if dir := os.Getenv("PICO_STORE_TEST_DIR"); dir != "" {
		return dir
	}
	return t.TempDir()
}

func TestPrivateCopiesAndClonesKeepEveryEditInTheProject(t *testing.T) {
	results, err := CheckIsolation(testDir(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		if r.Outcome != Isolated && r.Outcome != Unsupported {
			t.Errorf("%s (read-only store %v), %s: %s %s", r.Mode, r.ReadOnlyStore, r.Mutation, r.Outcome, r.Detail)
		}
	}
}
