package fsutil

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

func TestGlobDirsMatchesPHP(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"pkgs/a", "pkgs/b", "pkgs/.hidden", "pkgs/c d", "pkgs/z/deep", "other/x", "other/y", "lib-1", "lib-2", "brace{x}"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"pkgs/file", "other/f.txt"} {
		if err := os.WriteFile(filepath.Join(root, file), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(root, "other/x"), filepath.Join(root, "pkgs/link")); err != nil {
		t.Fatal(err)
	}
	patterns := []string{
		"pkgs/*", "pkgs/.*", "pkgs/?", "pkgs/[ab]", "pkgs/[!ab]", "pkgs/*/deep", "{pkgs,other}/*", "{other,pkgs}/{y,a,x}",
		"lib-*", "pkgs", "missing/*", "pkgs/file", "*/x", "./pkgs/a", "pkgs/c\\ d", "brace\\{x\\}", "{pkgs/{a,b},other}", "*",
		"pkgs/{}", "pkgs/", root + "/pkgs/*",
	}
	var want [][]string
	testphp.Composer(t, `
chdir($input['root']);
$out = [];
foreach ($input['patterns'] as $p) {
	$out[] = array_map(function ($v) { return rtrim(str_replace(DIRECTORY_SEPARATOR, '/', $v), '/'); }, glob($p, GLOB_MARK | GLOB_ONLYDIR | GLOB_BRACE));
}
echo json_encode($out);
`, map[string]any{"root": root, "patterns": patterns}, &want)
	t.Chdir(root)
	for i, pattern := range patterns {
		got := GlobDirs(pattern)
		if !slices.Equal(got, want[i]) && (len(got) != 0 || len(want[i]) != 0) {
			t.Errorf("GlobDirs(%q) = %q, PHP %q", pattern, got, want[i])
		}
	}
}
