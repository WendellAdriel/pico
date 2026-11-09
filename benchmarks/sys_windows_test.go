//go:build windows

package benchmarks

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPhysicalSizeCountsAHardLinkOnce(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a", "file"), string(make([]byte, 64*1024)))
	one, err := physicalSize([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	if one <= 0 {
		t.Fatalf("a 64 KB file uses %d bytes", one)
	}
	if err := os.Link(filepath.Join(dir, "a", "file"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if both, err := physicalSize([]string{dir}); err != nil || both != one {
		t.Errorf("with a hard link: %d bytes (%v), want %d", both, err, one)
	}
}
