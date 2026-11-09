package lock

import (
	"bytes"
	"path/filepath"
	"slices"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

// Import must keep everything an install reads from composer.lock: name, version, section, dist and source
// with their references, and the dependency links. It must not resolve, reorder sections or lose a package.
func TestImportKeepsWhatAnInstallNeeds(t *testing.T) {
	for _, path := range realLocks(t) {
		data := readFile(t, path)
		composer, _ := phpjson.Parse(data)
		imported, err := Import(data)
		if err != nil {
			t.Fatal(err)
		}
		encoded := imported.Encode()
		again, err := ParsePicoLock(encoded)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if !bytes.Equal(again.Encode(), encoded) {
			t.Errorf("%s: pico.lock does not round-trip", path)
		}
		want := Packages(composer)
		byName := map[string]Locked{}
		for _, p := range again.Packages {
			byName[p.Name] = p
		}
		if len(byName) != len(want) {
			t.Fatalf("%s: %d packages in pico.lock, %d in composer.lock", path, len(byName), len(want))
		}
		for _, w := range want {
			got := byName[w.Name].Package()
			w.Type = ""
			if got != w {
				t.Errorf("%s: %s\n got %+v\nwant %+v", path, w.Name, got, w)
			}
		}
		packages, _ := composer.Get("packages")
		for _, item := range append(slices.Clone(packages.Values), section(composer, "packages-dev")...) {
			name := text(item, "name")
			require, _ := item.Get("require")
			if string(phpjson.EncodePHPArray(objectOrEmpty(require))) != string(phpjson.EncodePHPArray(byName[name].Require)) {
				t.Errorf("%s: %s require changed", path, name)
			}
			for _, key := range extraKeys {
				v, ok := item.Get(key)
				g, gok := byName[name].Extras.Get(key)
				if ok != gok || string(phpjson.EncodePHPArray(v)) != string(phpjson.EncodePHPArray(g)) {
					t.Errorf("%s: %s %s changed", path, name, key)
				}
			}
		}
		if again.ContentHash != text(composer, "content-hash") || again.ComposerLock != composerLockDigest(data) {
			t.Errorf("%s: header %q %q", path, again.ContentHash, again.ComposerLock)
		}
		t.Logf("%s: composer.lock %d bytes, %d lines; pico.lock %d bytes, %d lines",
			filepath.Base(filepath.Dir(path)), len(data), bytes.Count(data, []byte("\n")), len(encoded), bytes.Count(encoded, []byte("\n")))
	}
}

func section(lock phpjson.Value, key string) []phpjson.Value {
	v, _ := lock.Get(key)
	return v.Values
}

func TestPicoLockKeepsPathPackagesAndShasums(t *testing.T) {
	data := readFile(t, filepath.Join(workspace, "apps", "api", "composer.lock"))
	before := data
	data = bytes.Replace(data, []byte(`"reference": "1.0.0"`), []byte(`"reference": "1.0.0", "shasum": "0123456789abcdef"`), 1)
	if bytes.Equal(before, data) {
		t.Fatal("test did not add a shasum")
	}
	imported, err := Import(data)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := ParsePicoLock(imported.Encode())
	if err != nil {
		t.Fatal(err)
	}
	var lib, withSum Locked
	for _, p := range lock.Packages {
		if p.Name == "acme/lib" {
			lib = p
		}
		if p.Dist.Shasum != "" {
			withSum = p
		}
	}
	if lib.Dist != (Origin{Type: "path", URL: "../../packages/lib", Reference: lib.Dist.Reference}) || lib.Dist.Reference == "" {
		t.Errorf("path package %+v", lib.Dist)
	}
	if relative, ok := lib.Extras.Get("transport-options"); !ok || len(relative.Keys) == 0 {
		t.Errorf("path package lost transport-options: %+v", lib.Extras)
	}
	if withSum.Dist.Shasum != "0123456789abcdef" {
		t.Errorf("dist shasum lost: %+v", withSum)
	}
}

func TestOriginSplitsOnFirstSpaceAndLastHash(t *testing.T) {
	for _, o := range []Origin{
		{Type: "path", URL: "../my lib", Reference: "abc"},
		{Type: "zip", URL: "https://example.test/a.zip#frag", Reference: "1.0.0"},
		{Type: "git", URL: "https://example.test/a.git", Reference: ""},
		{},
	} {
		if got := parseOrigin(originText(o)); got != o {
			t.Errorf("%+v came back as %+v", o, got)
		}
	}
}

func TestChooseWhichLockToRead(t *testing.T) {
	composerLock := readFile(t, filepath.Join(workspace, "apps", "api", "composer.lock"))
	current, _ := phpjson.Parse(composerLock)
	hash := text(current, "content-hash")
	imported, _ := Import(composerLock)
	picoLock := imported.Encode()

	// Composer ran "update" without a manifest change: same content hash, other packages.
	updatedByComposer := bytes.Replace(composerLock, []byte(`shared/1.0.0.zip`), []byte(`shared/1.0.1.zip`), 1)
	// composer.json changed and only Pico updated, with composer-lock off: composer.lock is now stale.
	stale := bytes.Replace(composerLock, []byte(hash), []byte("00000000000000000000000000000000"), 1)
	newHash := "ffffffffffffffffffffffffffffffff"
	picoAfterChange := imported
	picoAfterChange.ContentHash = newHash

	cases := []struct {
		name           string
		pico, composer []byte
		contentHash    string
		want           LockSource
	}{
		{"no lock", nil, nil, hash, NeedsUpdate},
		{"only composer.lock", nil, composerLock, hash, FromComposerLock},
		{"only pico.lock", picoLock, nil, hash, FromPicoLock},
		{"both in sync", picoLock, composerLock, hash, FromPicoLock},
		{"composer.lock changed after pico.lock", picoLock, updatedByComposer, hash, FromComposerLock},
		{"composer.lock stale, pico.lock current", picoAfterChange.Encode(), stale, newHash, FromPicoLock},
		{"composer.lock checked out with CRLF", picoLock, bytes.ReplaceAll(composerLock, []byte("\n"), []byte("\r\n")), hash, FromPicoLock},
	}
	for _, c := range cases {
		got, err := Choose(c.pico, c.composer, c.contentHash)
		if err != nil || got != c.want {
			t.Errorf("%s: got %v %v, want %v", c.name, got, err, c.want)
		}
	}
	if _, err := Choose([]byte("<<<<<<< HEAD\n"), composerLock, hash); err == nil {
		t.Error("a pico.lock with merge conflict markers must be an error, not a silent import")
	}
}

// Re-importing a changed composer.lock keeps the committed integrity of every package that did not change.
func TestReimportKeepsIntegrityOfUnchangedPackages(t *testing.T) {
	composerLock := readFile(t, filepath.Join(workspace, "apps", "api", "composer.lock"))
	previous, _ := Import(composerLock)
	for i := range previous.Packages {
		previous.Packages[i].Integrity = "sha256-" + previous.Packages[i].Name
	}
	changed := bytes.Replace(composerLock, []byte(`shared/1.0.0.zip`), []byte(`shared/1.0.1.zip`), 1)
	again, err := Import(changed)
	if err != nil {
		t.Fatal(err)
	}
	again.KeepIntegrity(previous)
	for _, p := range again.Packages {
		want := "sha256-" + p.Name
		if p.Name == "vendor/shared" {
			want = ""
		}
		if p.Integrity != want {
			t.Errorf("%s integrity %q, want %q", p.Name, p.Integrity, want)
		}
	}
}
