package exclude

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

var globs = []string{
	"tests", "/tests", "docs/", "/docs/api", "*.md", ".github", "*.{yml,yaml}", "src/**/fixtures", "**/*.txt",
	"a/**", "x?y", `\*literal`, `a\\b`, "{a,{b,c}}", "{a\\,b}", "[abc]", "[!a]x", "[^a]x", "a}b", "{a\\}b}",
	"(x)|+^$#", "phpunit.xml.dist", ".*", "foo/.bar", "{.x,y}", "a,b", "/**", "**", "a/**/b/**/c", "x/*/z",
}

// The PCRE source must match Symfony's Glob::toRegex with Composer's delimiters and anchors stripped.
func TestGlobToRegexMatchesSymfony(t *testing.T) {
	var want []string
	testphp.Composer(t, `
		echo json_encode(array_map(fn ($g) => substr(Symfony\Component\Finder\Glob::toRegex($g), 2, -2), $input));
	`, globs, &want)
	if len(want) != len(globs) {
		t.Fatalf("Composer returned %d patterns", len(want))
	}
	for i, glob := range globs {
		if got := globToRegex(glob); got != want[i] {
			t.Errorf("%q: got %q, want %q", glob, got, want[i])
		}
	}
}

const attributes = "# comment\n" +
	"/tests export-ignore\n" +
	"docs/ export-ignore\n" +
	"*.md  export-ignore\n" +
	"README.md -export-ignore\n" +
	"\t.github\texport-ignore\r\n" +
	"*.{yml,yaml} export-ignore\n" +
	"src/**/fixtures export-ignore\n" +
	"build/*.log export-ignore\n" +
	"a}b export-ignore\n" +
	"[!x]y.txt export-ignore\n" +
	"0\n" +
	"text eol=lf\n" +
	"keep.md export-ignore extra\n" +
	"/.* export-ignore\n" +
	"!/.gitkeep export-ignore\n" +
	// 2.11.4 (c5c4e0440): several attributes, quoted paths, macros, and pruning below excluded directories.
	"/bin export-ignore text\n" +
	"\"q r.txt\"export-ignore\n" +
	"\"o\\157.txt\" export-ignore\n" +
	"notes dist-ignore\n" +
	"[attr]dist-ignore export-ignore binary\n" +
	"[attr]loop-a loop-b\n" +
	"[attr]loop-b loop-a export-ignore\n" +
	"/looped loop-a\n" +
	"/valued export-ignore=yes\n" +
	"/bad.txt export-ignore @bad\n" +
	"/reserved export-ignore builtin_x\n" +
	"/vendor-bin export-ignore\n" +
	"/vendor-bin/keep.php -export-ignore\n"

var relativePaths = []string{
	"/tests", "/tests/a.php", "/src/tests/a.php", "/docs", "/docs/x", "/src/docs/x", "/CHANGELOG.md", "/README.md",
	"/sub/README.md", "/.github/workflows/ci.yml", "/config.yaml", "/src/a/b/fixtures/f.php", "/src/fixtures",
	"/build/x.log", "/build/sub/x.log", "/a}b", "/ay.txt", "/xy.txt", "/.env", "/sub/.env", "/.gitkeep", "/keep.md",
	"/src/Foo.php", "/.md", "/0",
	"/bin/x", "/q r.txt", "/oo.txt", "/notes/n.php", "/looped", "/valued", "/bad.txt", "/reserved", "/vendor-bin/keep.php",
	"/vendor-bin/sub/keep.php",
}

// Each path must get GitExcludeFilter's verdict for the same .gitattributes.
func TestGitFilterMatchesComposer(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte(attributes), 0o644); err != nil {
		t.Fatal(err)
	}
	var want map[string]bool
	testphp.Composer(t, `
		$filter = new Composer\Package\Archiver\GitExcludeFilter($input['dir']);
		$out = [];
		foreach ($input['paths'] as $path) { $out[$path] = $filter->filter($path, false); }
		echo json_encode($out);
	`, map[string]any{"dir": dir, "paths": relativePaths}, &want)
	filter, err := GitFilter(dir)
	if err != nil {
		t.Fatal(err)
	}
	excluded := 0
	for _, path := range relativePaths {
		if want[path] {
			excluded++
		}
		if got := filter.Exclude(path, false); got != want[path] {
			t.Errorf("%s: got %v, want %v", path, got, want[path])
		}
	}
	if excluded < 5 || excluded == len(relativePaths) {
		t.Fatalf("Composer excluded %d of %d paths", excluded, len(relativePaths))
	}
}

// The kept entries must be ArchivableFilesFinder's, links and empty directories included.
func TestFilesMatchesComposer(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "pkg")
	for name, content := range map[string]string{
		".gitattributes": "/tests export-ignore\n*.md export-ignore\n", "src/A.php": "a", "tests/T.php": "t", "README.md": "r",
		".git/HEAD": "h", "sub/.hg/x": "x", "sub/.git": "gitdir: x", "sub/file": "f", "lib/.svn/y": "y", "../outside.txt": "o", "../pkg-other/file.txt": "p",
	} {
		path := filepath.Join(source, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, empty := range []string{"empty", "tests/emptytest", "nested/deep/empty"} {
		if err := os.MkdirAll(filepath.Join(source, empty), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// link-sibling leads into pkg-other, whose path starts with the source's; link-git into .git (167aa37f2).
	links := map[string]string{
		"link-in": "src/A.php", "link-out": "../outside.txt", "link-dir": "src", "link-broken": "nope", "link-md": "README.md",
		"link-sibling": "../pkg-other/file.txt", "link-git": ".git/HEAD",
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(source, name)); err != nil {
			t.Fatal(err)
		}
	}
	var want []string
	testphp.Composer(t, `
		$out = [];
		foreach (new Composer\Package\Archiver\ArchivableFilesFinder($input, []) as $file) {
			$out[] = substr($file->getPathname(), strlen($input) + 1);
		}
		sort($out);
		echo json_encode($out);
	`, source, &want)
	got, err := Files(source)
	if err != nil {
		t.Fatal(err)
	}
	if len(want) < 5 || len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
}
