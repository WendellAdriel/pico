package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/packages"
)

// Archive file names follow getPackageFilenameParts: unsafe characters become dashes, a full sha1 dist
// reference replaces the version and adds the dist type, and the source reference adds its sha1's start.
func TestArchiveFileNamesFollowComposer(t *testing.T) {
	ptr := func(s string) *string { return &s }
	tagged := packages.New(packages.KindComplete, "Acme/Lib.Name", "1.0.0.0", "1.0.0")
	tagged.DistReference, tagged.SourceReference = ptr("v1.0.0"), ptr("abc")
	pinned := packages.New(packages.KindComplete, "acme/lib", "1.0.0.0", "1.0.0")
	pinned.DistReference, pinned.DistType = ptr("0123456789abcdef0123456789abcdef01234567"), ptr("zip")
	branch := packages.New(packages.KindComplete, "acme/lib", "dev-feature/x", "dev-feature/x")
	named := packages.New(packages.KindComplete, "acme/lib", "1.0.0.0", "1.0.0")
	for _, tc := range []struct {
		pkg  packages.Interface
		name *string
		want string
	}{
		{tagged, nil, "acme-lib-name-1.0.0-v1.0.0-a9993e"},
		{pinned, nil, "acme-lib-0123456789abcdef0123456789abcdef01234567-zip"},
		{branch, nil, "acme-lib-dev-feature-x"},
		{named, ptr("custom"), "custom-1.0.0"},
	} {
		if got := partsName(filenameParts(tc.pkg, tc.name)); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.pkg.PrettyName(), got, tc.want)
		}
	}
}

// On a color terminal archive draws the step, the Archive panel with the counts and the summary, and
// prints none of Composer's lines.
func TestArchiveDrawsThePanel(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "composer.json"), []byte(`{"name": "acme/app", "version": "1.2.0", "archive": {"exclude": ["/docs"]}}`))
	writeFile(t, filepath.Join(dir, "src", "App.php"), []byte("<?php\n"))
	writeFile(t, filepath.Join(dir, "docs", "guide.md"), []byte("# guide\n"))
	writeFile(t, filepath.Join(dir, "notes.md"), []byte("notes\n"))
	writeFile(t, filepath.Join(dir, ".gitattributes"), []byte("notes.md export-ignore\n"))
	t.Chdir(dir)
	r := runApp(t, []string{"archive", "-f", "zip"}, inDir(dir), withTerminals(), withOneStream(), withEnv("TERM", "xterm-256color"), withEnv("COLUMNS", "100"))
	got := ansi.Strip(r.stdout)
	for _, want := range []string{"pico  archive  composer.json · zip", "✓ Applied .gitattributes and archive excludes",
		"│ file    acme-app-1.2.0.zip", "│ folder  .", "│ files   3 included, 2 excluded", "✓ Archived the root package"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
	if r.code != 0 || strings.Contains(got, "Created:") || strings.Contains(got, "Creating the archive") {
		t.Errorf("code %d, output:\n%s", r.code, got)
	}
}
