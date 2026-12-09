package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The notices list what the release binaries contain, so a dependency or runtime change must regenerate them.
func TestThirdPartyNoticesAreCurrent(t *testing.T) {
	t.Chdir(filepath.Join("..", ".."))
	want, err := Notices()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(File)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("%s is out of date; run go run ./tools/notices", File)
	}
}
