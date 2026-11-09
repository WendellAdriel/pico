package lock

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"

	"github.com/WendellAdriel/pico/tests/parity"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := parity.RootDir()
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func realLocks(t *testing.T) []string {
	root := repoRoot(t)
	locks, err := filepath.Glob(filepath.Join(root, "benchmarks", "workloads", "*", "composer.lock"))
	if err != nil || len(locks) == 0 {
		t.Fatalf("no workload locks found: %v", err)
	}
	// PICO_EXTRA_LOCKS adds locks that are not in this repository, separated by the OS path list separator.
	if extra := os.Getenv("PICO_EXTRA_LOCKS"); extra != "" {
		locks = append(locks, filepath.SplitList(extra)...)
	}
	return locks
}

func TestComposerLocksRoundTripByteForByte(t *testing.T) {
	for _, path := range realLocks(t) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		lock, err := phpjson.Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		// Composer's JsonFile::write adds a newline after the encoded JSON.
		if out := append(phpjson.EncodePretty(lock), '\n'); !bytes.Equal(out, data) {
			t.Errorf("%s does not round-trip (%d bytes in, %d out)", path, len(data), len(out))
		}
	}
}

func TestContentHashMatchesTheWorkloadLocks(t *testing.T) {
	for _, path := range realLocks(t) {
		manifest, err := os.ReadFile(filepath.Join(filepath.Dir(path), "composer.json"))
		if err != nil {
			t.Fatal(err)
		}
		got, err := ContentHash(manifest)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(path)
		lock, _ := phpjson.Parse(data)
		if want, _ := lock.Get("content-hash"); got != want.Text {
			t.Errorf("%s: content hash %s, lock says %s", path, got, want.Text)
		}
	}
}

// Edge cases are checked against Composer itself: Locker::getContentHash from the pinned PHAR.
func TestContentHashMatchesComposerOnEdgeCases(t *testing.T) {
	php := os.Getenv("PICO_TEST_PHP")
	if php == "" {
		php = "php"
	}
	files, err := filepath.Glob(filepath.Join("testdata", "contenthash", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no edge cases: %v", err)
	}
	root := repoRoot(t)
	pin, err := parity.LoadPin(filepath.Join(root, "tests", "parity", "COMPOSER_PIN.json"))
	if err != nil {
		t.Fatal(err)
	}
	phar, err := parity.EnsurePhar(context.Background(), pin, filepath.Join(root, ".cache", "oracle"))
	if err != nil {
		t.Fatal(err)
	}
	script := `Phar::loadPhar($argv[1], 'composer.phar'); require 'phar://composer.phar/vendor/autoload.php';
		$out = []; foreach (array_slice($argv, 2) as $f) { $out[$f] = Composer\Package\Locker::getContentHash(file_get_contents($f)); }
		echo json_encode($out);`
	abs := make([]string, len(files))
	for i, f := range files {
		abs[i], _ = filepath.Abs(f)
	}
	output, err := exec.CommandContext(t.Context(), php, append([]string{"-r", script, phar}, abs...)...).Output() // #nosec G204 G702 -- PHP comes from the test environment.
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]string
	if err := json.Unmarshal(output, &want); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	for _, f := range abs {
		data, _ := os.ReadFile(f)
		got, err := ContentHash(data)
		if err != nil {
			t.Fatal(err)
		}
		if got != want[f] {
			t.Errorf("%s: content hash %s, Composer says %s", filepath.Base(f), got, want[f])
		}
	}
}
