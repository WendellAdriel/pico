package benchmarks

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckInstalledComparesVendorWithTheLock(t *testing.T) {
	root := t.TempDir()
	lock := `{"packages": [{"name": "a/one", "type": "library"}, {"name": "a/meta", "type": "metapackage"}],
		"packages-dev": [{"name": "b/dev", "type": "library"}]}`
	writeFile(t, filepath.Join(root, "benchmarks", "workloads", "app", "composer.lock"), lock)
	project := t.TempDir()
	writeFile(t, filepath.Join(project, "vendor", "a", "one", "composer.json"), "{}")
	// Some dists have no composer.json of their own.
	writeFile(t, filepath.Join(project, "vendor", "b", "dev", "README.md"), "")
	writeFile(t, filepath.Join(project, "vendor", "composer", "installed.json"), "{}")
	suite := &Suite{Root: root, Tool: Tool{Name: "tool"}}

	if err := suite.checkInstalled("app", project); err != nil {
		t.Fatalf("the locked set, with the metapackage absent from vendor/, was rejected: %v", err)
	}
	writeFile(t, filepath.Join(project, "vendor", "c", "extra", "composer.json"), "{}")
	if suite.checkInstalled("app", project) == nil {
		t.Error("an extra package was accepted")
	}
	if err := os.RemoveAll(filepath.Join(project, "vendor", "c")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(project, "vendor", "b")); err != nil {
		t.Fatal(err)
	}
	if suite.checkInstalled("app", project) == nil {
		t.Error("a missing dev package was accepted")
	}

	// A cloned workload's lock lives in the bench cache, not in benchmarks/workloads.
	writeFile(t, filepath.Join(root, ".cache", "bench", "workloads", "app", "composer.lock"), `{"packages": [{"name": "c/cloned"}]}`)
	writeFile(t, filepath.Join(project, "vendor", "c", "cloned", "composer.json"), "{}")
	if err := os.RemoveAll(filepath.Join(project, "vendor", "a")); err != nil {
		t.Fatal(err)
	}
	suite.Workloads = []Workload{{Name: "app", Repo: "https://example.com/app.git", Commit: "abc"}}
	if err := suite.checkInstalled("app", project); err != nil {
		t.Errorf("the cloned workload's lock was not used: %v", err)
	}
}

func TestResolvedDigestReadsEitherLock(t *testing.T) {
	composer, pico, other := t.TempDir(), t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(composer, "composer.lock"), `{"packages": [{"name": "b/two", "version": "v2.0.1"}],
		"packages-dev": [{"name": "a/one", "version": "1.0.0"}]}`)
	writeFile(t, filepath.Join(pico, "pico.lock"), "format: 2\nhash: cda2add6397422fb1a2eb5b9207f1575\n\npackages:\n  b/two:\n    version: v2.0.1\n\ndev:\n  a/one:\n    version: 1.0.0\n")
	writeFile(t, filepath.Join(other, "composer.lock"), `{"packages": [{"name": "b/two", "version": "v2.0.0"}, {"name": "a/one", "version": "1.0.0"}]}`)
	digest := func(dir string) string {
		t.Helper()
		d, err := ResolvedDigest(dir)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if digest(composer) == "" || digest(composer) != digest(pico) {
		t.Errorf("the same set has digests %q (composer.lock) and %q (pico.lock)", digest(composer), digest(pico))
	}
	if digest(composer) == digest(other) {
		t.Error("another version of b/two has the same digest")
	}
	if d := digest(t.TempDir()); d != "" {
		t.Errorf("a project without a lock has digest %q", d)
	}
}
