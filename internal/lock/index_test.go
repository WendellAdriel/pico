package lock

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"

	"github.com/WendellAdriel/pico/tests/parity"
)

var workspace = filepath.Join("testdata", "workspace")

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// The member locks were written by Composer 2.11.1 (update --no-install). They must stay usable by Composer
// and by any machine: no absolute paths, and the local package recorded by its relative path.
func TestWorkspaceMemberLocksArePortableComposerLocks(t *testing.T) {
	root, _ := filepath.Abs(workspace)
	for _, member := range []string{"api", "web", "admin"} {
		data := readFile(t, filepath.Join(workspace, "apps", member, "composer.lock"))
		if bytes.Contains(data, []byte(root)) || bytes.Contains(data, []byte(filepath.ToSlash(root))) {
			t.Errorf("%s lock contains the absolute workspace path", member)
		}
		lock, err := phpjson.Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		if out := append(phpjson.EncodePretty(lock), '\n'); !bytes.Equal(out, data) {
			t.Errorf("%s lock does not round-trip", member)
		}
		hash, _ := ContentHash(readFile(t, filepath.Join(workspace, "apps", member, "composer.json")))
		if want, _ := lock.Get("content-hash"); hash != want.Text {
			t.Errorf("%s content hash %s, lock says %s", member, hash, want.Text)
		}
	}
	api, _ := phpjson.Parse(readFile(t, filepath.Join(workspace, "apps", "api", "composer.lock")))
	lib := Packages(api)[0]
	if lib.Name != "acme/lib" || lib.Dist.Type != "path" || lib.Dist.URL != "../../packages/lib" {
		t.Fatalf("local package locked as %+v", lib)
	}
}

func TestIndexIsRebuiltFromTheLockAndNoticesChanges(t *testing.T) {
	imported, err := Import(readFile(t, filepath.Join(workspace, "apps", "api", "composer.lock")))
	if err != nil {
		t.Fatal(err)
	}
	data := imported.Encode()
	stored := map[string]string{"dist:zip:https://dist.example.test/vendor/shared/1.0.0.zip#1.0.0": "sha256-shared-1"}
	index, err := BuildIndex(data, stored)
	if err != nil {
		t.Fatal(err)
	}
	if !index.Fresh(data) {
		t.Fatal("index is not fresh for its own lock")
	}
	changed := bytes.Replace(data, []byte(`shared/1.0.0.zip`), []byte(`shared/1.0.1.zip`), 1)
	if bytes.Equal(changed, data) {
		t.Fatal("test did not change the lock")
	}
	if index.Fresh(changed) {
		t.Fatal("index did not notice a changed lock")
	}
	again, _ := BuildIndex(data, stored)
	if !slices.Equal(index.Packages, again.Packages) {
		t.Fatal("rebuilding from the same lock and store gave a different index")
	}

	// Offline: the dev tool is missing from the store, which blocks a dev install but not a production one.
	if missing := index.Missing(false); len(missing) != 1 || missing[0].Name != "vendor/devtool" {
		t.Errorf("missing for a dev install: %+v", missing)
	}
	if missing := index.Missing(true); len(missing) != 0 {
		t.Errorf("missing for a production install: %+v", missing)
	}
}

// Production installs use the "packages" section only. Composer's own view of the same lock must agree.
func TestProductionPackagesMatchComposer(t *testing.T) {
	php := os.Getenv("PICO_TEST_PHP")
	if php == "" {
		php = "php"
	}
	root, err := parity.RootDir()
	if err != nil {
		t.Fatal(err)
	}
	pin, err := parity.LoadPin(filepath.Join(root, "tests", "parity", "COMPOSER_PIN.json"))
	if err != nil {
		t.Fatal(err)
	}
	phar, err := parity.EnsurePhar(context.Background(), pin, filepath.Join(root, ".cache", "oracle"))
	if err != nil {
		t.Fatal(err)
	}
	for _, workload := range []string{"laravel", "symfony"} {
		dir := filepath.Join(root, "benchmarks", "workloads", workload)
		home := t.TempDir()
		cmd := exec.CommandContext(t.Context(), php, phar, "show", "--locked", "--no-dev", "--name-only", "--no-plugins", "--no-scripts", "--no-interaction") // #nosec G204 G702 -- PHP comes from the test environment.
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "HOME="+home, "COMPOSER_HOME="+home, "COMPOSER_CACHE_DIR="+home, "COMPOSER_DISABLE_NETWORK=1")
		output, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: %v", workload, err)
		}
		want := strings.Fields(string(output))
		lock, _ := phpjson.Parse(readFile(t, filepath.Join(dir, "composer.lock")))
		var got []string
		for _, p := range Packages(lock) {
			if !p.Dev {
				got = append(got, p.Name)
			}
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s production packages differ\n got %v\nwant %v", workload, got, want)
		}
	}
}

func BenchmarkLaravelLockReadAndWrite(b *testing.B) {
	root, err := parity.RootDir()
	if err != nil {
		b.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "benchmarks", "workloads", "laravel", "composer.lock"))
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		lock, err := phpjson.Parse(data)
		if err != nil {
			b.Fatal(err)
		}
		_ = phpjson.EncodePretty(lock)
	}
}

// Integrity values in pico.lock say what a package should hash to, not that the store has it.
func TestMissingDependsOnTheStoreNotTheLock(t *testing.T) {
	imported, err := Import(readFile(t, filepath.Join(workspace, "apps", "api", "composer.lock")))
	if err != nil {
		t.Fatal(err)
	}
	for i := range imported.Packages {
		imported.Packages[i].Integrity = "sha256-committed"
	}
	index, err := BuildIndex(imported.Encode(), map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range index.Missing(false) {
		names = append(names, e.Name)
	}
	if !slices.Equal(names, []string{"vendor/shared", "vendor/devtool"}) {
		t.Errorf("missing with an empty store: %v", names)
	}
}

// Packages lists the locked packages, production first, in lock order.
func Packages(lock phpjson.Value) []Package {
	var packages []Package
	for _, section := range []string{"packages", "packages-dev"} {
		list, _ := lock.Get(section)
		for _, item := range list.Values {
			p := Package{Name: text(item, "name"), Version: text(item, "version"), Dev: section == "packages-dev"}
			p.Dist, p.Source = origin(item, "dist"), origin(item, "source")
			packages = append(packages, p)
		}
	}
	return packages
}
