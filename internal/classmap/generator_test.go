package classmap

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

var scanTree = map[string]string{
	"src/Acme/Foo.php":         "<?php\nnamespace Acme;\nclass Foo {}\n",
	"src/Acme/Bar.php":         "<?php\nnamespace Acme;\nclass Baz {}\n",
	"src/Acme/Sub/Qux.php":     "<?php\nnamespace Acme\\Sub;\nclass Qux {}\ninterface Other {}\n",
	"src/Acme/.hidden.php":     "<?php\nclass Hidden {}\n",
	"src/.git/Vcs.php":         "<?php\nclass Vcs {}\n",
	"src/.dot/Dotted.php":      "<?php\nclass Dotted {}\n",
	"src/Acme/notes.txt":       "<?php\nclass Notes {}\n",
	"src/Acme/Inc.inc":         "<?php\nnamespace Acme;\nclass Inc {}\n",
	"lib/Old/Style/Thing.php":  "<?php\nclass Old_Style_Thing {}\n",
	"lib/Old/Style/Wrong.php":  "<?php\nclass Old_Style_Other {}\n",
	"classes/Dup.php":          "<?php\nclass Dup {}\nclass Single {}\n",
	"classes/tests/Dup.php":    "<?php\nclass Dup {}\n",
	"other/Dup.php":            "<?php\nclass Dup {}\n",
	"other/teſts/Dup.php":      "<?php\nclass Dup {}\n",
	"other/Fixtures/Only.php":  "<?php\nclass Dup {}\nclass FixtureOnly {}\n",
	"case/Foo/A.php":           "<?php\nclass CaseA {}\n",
	"case/foo/B.php":           "<?php\nclass CaseB {}\n",
	"case/tests/X/C.php":       "<?php\nclass CaseC {}\n",
	"case/tests/x/D.php":       "<?php\nclass CaseD {}\n",
	"excluded/Skip/E.php":      "<?php\nclass Excluded {}\n",
	"excluded/Keep.php":        "<?php\nclass Kept {}\n",
	"glob1/G1.php":             "<?php\nclass G1 {}\n",
	"glob2/G2.php":             "<?php\nclass G2 {}\n",
	"single/File.php":          "<?php\nclass SingleFile {}\n",
	"psr4root/Rooted.php":      "<?php\nclass Rooted {}\nclass Misplaced {}\n",
	"psr4root/Deep/Nested.php": "<?php\nnamespace Deep;\nclass Nested {}\n",
}

type scan struct {
	Path      string `json:"path"`
	Type      string `json:"type"`
	Namespace string `json:"namespace"`
	Exclude   string `json:"exclude,omitempty"`
}

var scans = []scan{
	{Path: "src/", Type: TypePsr4, Namespace: `Acme\`},
	{Path: "src", Type: TypeClassmap},
	{Path: "lib", Type: TypePsr0, Namespace: "Old_"},
	{Path: "classes", Type: TypeClassmap},
	{Path: "linked", Type: TypeClassmap},
	{Path: "other", Type: TypeClassmap},
	{Path: "case", Type: TypeClassmap},
	{Path: "excluded", Type: TypeClassmap, Exclude: "/excluded/Skip/"},
	{Path: "glob*", Type: TypeClassmap},
	{Path: "single/File.php", Type: TypeClassmap},
	{Path: "psr4root", Type: TypePsr4, Namespace: ""},
}

const scanScript = `
	chdir($input['dir']);
	$generator = new Composer\ClassMapGenerator\ClassMapGenerator(['php', 'inc', 'hh']);
	$generator->avoidDuplicateScans();
	foreach ($input['scans'] as $scan) {
		$exclude = isset($scan['exclude']) ? '{'.preg_quote($scan['exclude']).'}' : null;
		$generator->scanPaths($scan['path'], $exclude, $scan['type'], $scan['type'] === 'classmap' ? null : $scan['namespace']);
	}
	$map = $generator->getClassMap();
	$out = [
		'classes' => array_keys($map->getMap()), 'paths' => array_values($map->getMap()),
		'ambiguous' => $map->getAmbiguousClasses(), 'allAmbiguous' => $map->getAmbiguousClasses(false),
		'folders' => $map->getAmbiguousFolders(), 'allFolders' => $map->getAmbiguousFolders(false),
		'violations' => $map->getPsrViolations(),
	];
	$map->clearPsrViolationsByPath($input['dir'].'/lib');
	$out['cleared'] = $map->getPsrViolations();
	$map->sort();
	$out['sorted'] = array_keys($map->getMap());
	echo json_encode($out);
`

type scanResult struct {
	Classes      []string            `json:"classes"`
	Paths        []string            `json:"paths"`
	Ambiguous    map[string][]string `json:"ambiguous"`
	AllAmbiguous map[string][]string `json:"allAmbiguous"`
	Folders      [][]string          `json:"folders"`
	AllFolders   [][]string          `json:"allFolders"`
	Violations   []string            `json:"violations"`
	Cleared      []string            `json:"cleared"`
	Sorted       []string            `json:"sorted"`
}

func scanFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range scanTree {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("classes", filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Scanning classmap, psr-0 and psr-4 paths must find the same classes in the same order as Composer, with
// the same duplicates, case conflicts and PSR violations.
func TestScanPathsMatchesComposer(t *testing.T) {
	dir := scanFixture(t)
	var want scanResult
	testphp.Composer(t, scanScript, map[string]any{"dir": dir, "scans": scans}, &want)

	t.Chdir(dir)
	for _, cached := range []bool{false, true} {
		g := NewGenerator([]string{"php", "inc", "hh"}, dir)
		if cached {
			g.Cache = OpenCache(filepath.Join(t.TempDir(), "cache.json"))
		}
		for _, s := range scans {
			var exclude *regexp.Regexp
			if s.Exclude != "" {
				exclude = regexp.MustCompile(regexp.QuoteMeta(s.Exclude))
			}
			if err := g.ScanPaths(s.Path, exclude, s.Type, s.Namespace); err != nil {
				t.Fatal(err)
			}
		}
		got := scanResult{Classes: g.Map.Classes(), Ambiguous: map[string][]string{}, AllAmbiguous: map[string][]string{},
			Folders: g.Map.AmbiguousFolders(true), AllFolders: g.Map.AmbiguousFolders(false), Violations: g.Map.PsrViolations()}
		for _, class := range got.Classes {
			path, _ := g.Map.Path(class)
			got.Paths = append(got.Paths, path)
		}
		for _, a := range g.Map.AmbiguousClasses(true) {
			got.Ambiguous[a.Class] = a.Paths
		}
		for _, a := range g.Map.AmbiguousClasses(false) {
			got.AllAmbiguous[a.Class] = a.Paths
		}
		g.Map.ClearPsrViolationsByPath(dir + "/lib")
		got.Cleared = g.Map.PsrViolations()
		g.Map.Sort()
		got.Sorted = g.Map.Classes()
		compareScan(t, got, want)
	}
}

func compareScan(t *testing.T, got, want scanResult) {
	t.Helper()
	check := func(name string, equal bool, g, w any) {
		if !equal {
			t.Errorf("%s\n got: %q\nwant: %q", name, g, w)
		}
	}
	check("classes", slices.Equal(got.Classes, want.Classes), got.Classes, want.Classes)
	check("paths", slices.Equal(got.Paths, want.Paths), got.Paths, want.Paths)
	check("ambiguous", equalGroups(got.Ambiguous, want.Ambiguous), got.Ambiguous, want.Ambiguous)
	check("all ambiguous", equalGroups(got.AllAmbiguous, want.AllAmbiguous), got.AllAmbiguous, want.AllAmbiguous)
	check("folders", slices.EqualFunc(got.Folders, want.Folders, slices.Equal), got.Folders, want.Folders)
	check("all folders", slices.EqualFunc(got.AllFolders, want.AllFolders, slices.Equal), got.AllFolders, want.AllFolders)
	check("violations", slices.Equal(got.Violations, want.Violations), got.Violations, want.Violations)
	check("cleared", slices.Equal(got.Cleared, want.Cleared), got.Cleared, want.Cleared)
	check("sorted", slices.Equal(got.Sorted, want.Sorted), got.Sorted, want.Sorted)
}

func equalGroups(a, b map[string][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if !slices.Equal(v, b[k]) {
			return false
		}
	}
	return true
}

func TestCandidatePath(t *testing.T) {
	for _, c := range []struct {
		path, want string
		stream     bool
	}{
		{"src//A.php", "/proj/src/A.php", false},
		{"/abs//dir///A.php", "/abs/dir/A.php", false},
		{"/abs/A.php", "/abs/A.php", false},
		{`C:\dir\\A.php`, `C:\dir/A.php`, false},
		{"/data/x://y.php", "/data/x://y.php", false},
		{"phar://x.phar//src/A.php", "phar://x.phar/src/A.php", true},
	} {
		got, stream := candidatePath(c.path, "/proj")
		if got != c.want || stream != c.stream {
			t.Errorf("candidatePath(%q) = %q, %v; want %q, %v", c.path, got, stream, c.want, c.stream)
		}
	}
}
