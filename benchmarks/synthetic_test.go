package benchmarks

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestGenerateSyntheticIsDeterministicAndConflicting(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	for _, dir := range []string{first, second} {
		if err := GenerateSynthetic(filepath.Join(dir, "mirror"), filepath.Join(dir, "project")); err != nil {
			t.Fatal(err)
		}
	}
	for i := range syntheticPackages {
		rel := filepath.Join("mirror", "p2", "synthetic", filepath.Base(syntheticName(i))+".json")
		a, err := os.ReadFile(filepath.Join(first, rel))
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(second, rel))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a, b) {
			t.Fatalf("%s differs between two runs with the same seed", rel)
		}
	}

	// The newest version of every package together is not a solution: some newest version conflicts with
	// the newest version (1.19.0) of another package. And 1.0.0 never conflicts, so a solution exists.
	newestConflicts := 0
	for i := range syntheticPackages {
		data, err := os.ReadFile(filepath.Join(first, "mirror", "p2", "synthetic", filepath.Base(syntheticName(i))+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var file struct {
			Packages map[string][]struct {
				Version  string            `json:"version"`
				Require  map[string]string `json:"require"`
				Conflict map[string]string `json:"conflict"`
			} `json:"packages"`
		}
		if err := json.Unmarshal(data, &file); err != nil {
			t.Fatal(err)
		}
		versions := file.Packages[syntheticName(i)]
		if len(versions) != syntheticVersions || versions[0].Version != "1.19.0" {
			t.Fatalf("%s: %d versions, newest %s", syntheticName(i), len(versions), versions[0].Version)
		}
		newestConflicts += len(versions[0].Conflict)
		oldest := versions[len(versions)-1]
		if oldest.Version != "1.0.0" || len(oldest.Conflict) > 0 {
			t.Fatalf("%s 1.0.0 conflicts with %v", syntheticName(i), oldest.Conflict)
		}
		for name, constraint := range oldest.Require {
			if constraint != "^1.0" {
				t.Fatalf("%s 1.0.0 requires %s %s, so the all-1.0.0 solution may not exist", syntheticName(i), name, constraint)
			}
		}
	}
	if newestConflicts < syntheticPackages/4 {
		t.Errorf("only %d conflicts among the newest versions; the solver would barely backtrack", newestConflicts)
	}
}
