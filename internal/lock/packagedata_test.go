package lock

import (
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

const registryLock = `{"content-hash": "x", "packages": [
  {"name": "acme/lib", "version": "1.2.0", "source": {"type": "git", "url": "https://example.test/lib.git", "reference": "aaa"},
   "dist": {"type": "zip", "url": "https://example.test/lib.zip", "reference": "aaa", "shasum": "abc"},
   "require": {"php": ">=8.1"}, "provide": {"psr/log-implementation": "3.0"}, "type": "library", "bin": ["bin/lib"],
   "extra": {"branch-alias": {"dev-main": "1.x-dev"}}, "autoload": {"psr-4": {"Acme\\Lib\\": "src/"}}, "license": ["MIT"],
   "description": "A lib", "time": "2024-01-01T00:00:00+00:00", "notification-url": "https://packagist.org/downloads/",
   "support": {"issues": "https://example.test/issues"}}
], "packages-dev": []}`

const libManifest = `{"name": "acme/lib", "description": "A lib", "type": "library", "license": ["MIT"], "bin": ["bin/lib"],
  "require": {"php": ">=8.1"}, "provide": {"psr/log-implementation": "3.0"}, "extra": {"branch-alias": {"dev-main": "1.x-dev"}},
  "autoload": {"psr-4": {"Acme\\Lib\\": "src/"}}, "autoload-dev": {"psr-4": {"Acme\\Lib\\Tests\\": "tests/"}},
  "config": {"sort-packages": true}, "minimum-stability": "dev"}`

// The rebuilt entry must load to the package composer.lock describes, less the registry-only fields.
func TestPackageDataMatchesTheRegistryEntry(t *testing.T) {
	pl, err := Import([]byte(registryLock))
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := phpjson.DecodeString(libManifest, true)
	if err != nil {
		t.Fatal(err)
	}
	rebuilt, err := pl.Packages[0].PackageData(manifest.(*phpjson.Array))
	if err != nil {
		t.Fatal(err)
	}
	original, _ := phpjson.DecodeString(registryLock, true)
	entry, _ := original.(*phpjson.Array).GetString("packages")
	want := dump(t, entry.(*phpjson.Array).Values()[0].(*phpjson.Array))
	got := dump(t, rebuilt)
	for _, key := range []string{"time", "notification-url", "support"} {
		want.DeleteString(key)
	}
	// autoload-dev is in the package's composer.json, which a VCS repository also hands Composer.
	got.DeleteString("autoload-dev")
	if g, w := encode(t, got), encode(t, want); g != w {
		t.Fatalf("rebuilt entry\n got: %s\nwant: %s", g, w)
	}
}

func dump(t *testing.T, data *phpjson.Array) *phpjson.Array {
	t.Helper()
	pkg, err := packages.Loader{LoadOptions: true}.Load(data, packages.KindComplete)
	if err != nil {
		t.Fatal(err)
	}
	return packages.Dump(pkg)
}

func encode(t *testing.T, a *phpjson.Array) string {
	t.Helper()
	out, err := phpjson.Encode(a, 0)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
