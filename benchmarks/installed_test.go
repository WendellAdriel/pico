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
	writeFile(t, filepath.Join(project, "vendor", "b", "dev", "composer.json"), "{}")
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
}
