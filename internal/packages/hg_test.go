package packages

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
)

func TestHgBranchesMatchComposer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hg stand-in is a shell script")
	}
	outputs := [][2]string{
		{"default    5:aaaaaaaaaaaa\n2.x   4:bbbb (inactive)\n-dash 1:cc\n123  0:abcdef\nnohash 9:XYZ\n0 3:ab\n", " * 3.x   6:ffff\n   2.x   4:9999\n   12   7:aaaa\n   -skip   1:x\n0\n"},
		{"", ""},
		{"\n\nonly   1:abc   \r\n", "   *  marked   2:any thing here\n"},
	}
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	writeStubs(t, bin)
	var dirs []string
	for i, out := range outputs {
		dir := filepath.Join(root, "case"+string(rune('a'+i)))
		write(t, dir, "branches", out[0])
		write(t, dir, "bookmarks", out[1])
		dirs = append(dirs, dir)
	}
	var want []string
	script := `
		$config = new Composer\Config(false);
		$process = new Composer\Util\ProcessExecutor();
		$out = [];
		foreach ($input as $dir) {
			putenv('HG_FIXTURE='.$dir);
			$_SERVER['HG_FIXTURE'] = $dir;
			$driver = new Composer\Repository\Vcs\HgDriver(['url' => $dir], new Composer\IO\NullIO(), $config, new Composer\Util\HttpDownloader(new Composer\IO\NullIO(), $config), $process);
			$out[] = json_encode($driver->getBranches());
		}
		echo json_encode($out);`
	environ := append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	testphp.ComposerEnv(t, script, environ, dirs, &want)
	for i, out := range outputs {
		if got := phpjson.MustEncode(HgBranches(out[0], out[1]), 0); got != want[i] {
			t.Errorf("HgBranches(%q, %q) = %s, Composer %s", out[0], out[1], got, want[i])
		}
	}
}
