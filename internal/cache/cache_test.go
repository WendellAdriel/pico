package cache

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WendellAdriel/pico/internal/testphp"
)

const keyScript = `
use Composer\Cache;
use Composer\Pcre\Preg;
$out = [];
foreach ($input['names'] as $name) {
	$row = [];
	foreach ($input['allowlists'] as $allowlist) {
		$row[] = Preg::replace('{[^'.$allowlist.']}i', '-', $name);
	}
	$out[] = ['keys' => $row, 'usable' => Cache::isUsable($name), 'dir' => Preg::replace('{[^a-z0-9.]}i', '-', $name)];
}
echo json_encode($out);
`

func TestKeysMatchComposer(t *testing.T) {
	allowlists := []string{DefaultAllowlist, FilesAllowlist, RepoAllowlist}
	names := []string{"provider-a$b.json", "packages.json", "Vendor/Pkg/1.0.zip", "p2~dev.json", "a b\\c", "x\u212ay", "é", "/dev/null", "NUL", "dir/$null/x", "nul.txt", "/tmp/nul", "C:\\nul\\"}
	rng := rand.New(rand.NewPCG(3, 3)) // #nosec G404 -- seeded, repeatable test data.
	alphabet := []string{"a", "Z", "0", "9", ".", "_", "/", "$", "~", "-", "\\", " ", "é", "\u212a", "N", "U", "L", "n", "u", "l"}
	for range 500 {
		var b strings.Builder
		for range 1 + rng.IntN(12) {
			b.WriteString(alphabet[rng.IntN(len(alphabet))])
		}
		names = append(names, b.String())
	}
	var want []struct {
		Keys   []string `json:"keys"`
		Usable bool     `json:"usable"`
		Dir    string   `json:"dir"`
	}
	testphp.Composer(t, keyScript, map[string]any{"names": names, "allowlists": allowlists}, &want)
	for i, name := range names {
		for j, allowlist := range allowlists {
			if got := New(nil, t.TempDir(), allowlist, false).key(name); got != want[i].Keys[j] {
				t.Errorf("key(%q, %q) = %q, Composer %q", name, allowlist, got, want[i].Keys[j])
			}
		}
		if got := IsUsable(name); got != want[i].Usable {
			t.Errorf("IsUsable(%q) = %v, Composer %v", name, got, want[i].Usable)
		}
		if got := DirName(name); got != want[i].Dir {
			t.Errorf("DirName(%q) = %q, Composer %q", name, got, want[i].Dir)
		}
	}
}

func TestReadWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo", "https---repo.packagist.org")
	c := New(nil, dir, RepoAllowlist, false)
	if !c.Write("provider-vendor/pkg.json", []byte("{}")) {
		t.Fatal("write failed")
	}
	if data, ok := c.Read("provider-vendor/pkg.json"); !ok || string(data) != "{}" {
		t.Fatalf("read %q %v", data, ok)
	}
	if _, err := os.Stat(filepath.Join(dir, "provider-vendor-pkg.json")); err != nil {
		t.Fatal(err)
	}
	if sum, ok := c.SHA256("provider-vendor/pkg.json"); !ok || sum != "44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a" {
		t.Fatalf("sha256 %q", sum)
	}
}

func TestReadOnlyCacheReadsButNeverWrites(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.json"), []byte("cached"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := New(nil, dir, DefaultAllowlist, true)
	if c.Write("b.json", []byte("x")) || c.Remove("a.json") || c.Clear() {
		t.Fatal("read-only cache changed files")
	}
	if data, ok := c.Read("a.json"); !ok || string(data) != "cached" {
		t.Fatalf("read %q %v", data, ok)
	}
	missing := New(nil, filepath.Join(dir, "missing"), DefaultAllowlist, true)
	if missing.Write("x", []byte("x")) || fileExists(filepath.Join(dir, "missing")) {
		t.Fatal("read-only cache created its directory")
	}
}

func TestNullDeviceDisablesTheCache(t *testing.T) {
	c := New(nil, "/dev/null", DefaultAllowlist, false)
	if c.Enabled() || c.Write("a", []byte("x")) {
		t.Fatal("a /dev/null cache is enabled")
	}
}

func TestGCRemovesExpiredThenLeastRecentlyUsed(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	write := func(name string, size int, modified, accessed time.Time) {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, accessed, modified); err != nil {
			t.Fatal(err)
		}
	}
	write("old", 10, now.Add(-2*time.Hour), now)
	write("used-long-ago", 10, now, now.Add(-time.Hour))
	write("used-recently", 10, now, now)
	c := New(nil, dir, DefaultAllowlist, false)
	if !c.GC(time.Hour, 15) {
		t.Fatal("gc did not run")
	}
	for name, kept := range map[string]bool{"old": false, "used-long-ago": false, "used-recently": true} {
		if fileExists(filepath.Join(dir, name)) != kept {
			t.Errorf("%s kept = %v, want %v", name, !kept, kept)
		}
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
