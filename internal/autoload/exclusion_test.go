package autoload

import (
	"os"
	"path/filepath"
	"testing"
)

// A project under a folder name that is not valid UTF-8 still gets its vendor folder excluded.
func TestExclusionRegexAcceptsNonUTF8Paths(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.ToSlash(filepath.Join(root, "caf\xe9"))
	if err := os.MkdirAll(project+"/vendor", 0o755); err != nil {
		t.Skipf("the file system rejects the name: %v", err)
	}
	g := &generator{cwd: project, realCwd: project, vendorPath: project + "/vendor"}
	excluded := g.exclusionRegex(project, nil)
	if excluded == nil {
		t.Fatal("no exclusion regex")
	}
	if !excluded.MatchString(project + "/vendor/acme/A.php") {
		t.Error("the vendor file is not excluded")
	}
	if excluded.MatchString(project + "/src/A.php") {
		t.Error("a project file is excluded")
	}
}
