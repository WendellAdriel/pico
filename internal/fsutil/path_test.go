package fsutil

import (
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

var pathSamples = []string{
	"", "/", "//", "///", ".", "..", "./", "a", "a/", "/a", "/a/", "/a/b", "/a//b/", "a/./b", "a/../b", "../a", "../../a/b",
	"/a/../../b", "/a/b/../..", "a/b/../../..", `C:\foo\bar`, `c:/foo/../bar`, "C:", "c:", "C:/", `\\server\share\x`,
	"//server/share", "file:///tmp/x", "phar://c:/foo/../bar", "http://example.com/a/../b", "vendor/composer/../bin",
	"/project/vendor/composer", "/project/vendor", "/project/src", "/other/place", "/a/b/c/d", "/a/x/y", "/x",
}

var pathPairs = [][2]string{
	{"/project/vendor/composer", "/project/vendor/foo/bar"},
	{"/project/vendor/composer", "/project/src"},
	{"/project/vendor/composer", "/project"},
	{"/project/vendor/composer", "/project/vendor/composer"},
	{"/project/vendor/composer", "/project/vendor/composer/sub"},
	{"/project/vendor", "/project/vendor/bin"},
	{"/project/vendor/composer", "/other/lib"},
	{"/a/b/c", "/a/d"},
	{"/a", "/b"},
	{"/a/b", "/c/d"},
	{"/a/b/c/d", "/x/y"},
	{"/", "/a"},
	{"/a/b", "/a/b/c/../d"},
	{"/a/b/", "/a/b/c"},
	{"C:/project/vendor/composer", "C:/project/src"},
	{"C:/project/vendor/composer", "D:/lib"},
	{"c:/a", "C:/a/b"},
	{"/project/vendor/composer", "/project/vendor/composer/../foo"},
	{"/proj/vendor/composer", "/proj/vendor-other/x"},
	{"/home/user/app/vendor/bin", "/home/user/app/vendor/bin/../phpunit/phpunit/phpunit"},
}

type pathCase struct {
	Normalized []string    `json:"normalized"`
	Absolute   []bool      `json:"absolute"`
	Shortest   [4][]string `json:"shortest"`
	Code       [8][]string `json:"code"`
}

// The path helpers must give Composer's exact strings: installed.json, installed.php and every autoload
// file embed them.
func TestPathHelpersMatchComposer(t *testing.T) {
	var want pathCase
	testphp.Composer(t, `
		$fs = new Composer\Util\Filesystem();
		$out = ['normalized' => array_map([$fs, 'normalizePath'], $input['samples']), 'absolute' => array_map([$fs, 'isAbsolutePath'], $input['samples']), 'shortest' => [], 'code' => []];
		foreach ([[false, false], [true, false], [false, true], [true, true]] as $i => [$dirs, $rel]) {
			$out['shortest'][$i] = array_map(fn ($p) => $fs->findShortestPath($p[0], $p[1], $dirs, $rel), $input['pairs']);
		}
		foreach ([0, 1, 2, 3, 4, 5, 6, 7] as $i) {
			$out['code'][$i] = array_map(fn ($p) => $fs->findShortestPathCode($p[0], $p[1], (bool) ($i & 1), (bool) ($i & 2), (bool) ($i & 4)), $input['pairs']);
		}
		echo json_encode($out);
	`, map[string]any{"samples": pathSamples, "pairs": pathPairs}, &want)

	for i, sample := range pathSamples {
		if got := NormalizePath(sample); got != want.Normalized[i] {
			t.Errorf("NormalizePath(%q) = %q, want %q", sample, got, want.Normalized[i])
		}
		if got := IsAbsolutePath(sample); got != want.Absolute[i] {
			t.Errorf("IsAbsolutePath(%q) = %v, want %v", sample, got, want.Absolute[i])
		}
	}
	for variant, flags := range [][2]bool{{false, false}, {true, false}, {false, true}, {true, true}} {
		for i, pair := range pathPairs {
			if got := FindShortestPath(pair[0], pair[1], flags[0], flags[1]); got != want.Shortest[variant][i] {
				t.Errorf("FindShortestPath(%q, %q, %v, %v) = %q, want %q", pair[0], pair[1], flags[0], flags[1], got, want.Shortest[variant][i])
			}
		}
	}
	for variant := range 8 {
		directories, static, relative := variant&1 != 0, variant&2 != 0, variant&4 != 0
		for i, pair := range pathPairs {
			if got := FindShortestPathCode(pair[0], pair[1], directories, static, relative); got != want.Code[variant][i] {
				t.Errorf("FindShortestPathCode(%q, %q, %v, %v, %v) = %q, want %q", pair[0], pair[1], directories, static, relative, got, want.Code[variant][i])
			}
		}
	}
}
