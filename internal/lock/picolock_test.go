package lock

import (
	"bytes"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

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
		sameAsYAML(t, encoded)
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
		if again.ContentHash != text(composer, "content-hash") || again.ComposerLock != TextDigest(data) {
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

func str(s string) phpjson.Value { return phpjson.Value{Kind: '"', Text: s} }

func links(pairs ...string) phpjson.Value {
	v := phpjson.Value{Kind: '{'}
	for i := 0; i+1 < len(pairs); i += 2 {
		v.Keys, v.Values = append(v.Keys, pairs[i]), append(v.Values, str(pairs[i+1]))
	}
	return v
}

func TestPicoLockRoundTrip(t *testing.T) {
	long := links()
	for i := range 12 {
		long.Keys, long.Values = append(long.Keys, fmt.Sprintf("acme/dependency-%02d", i)), append(long.Values, str("^1.0 || ^2.0"))
	}
	transport, _ := phpjson.Parse([]byte(`{"relative": true, "symlink": false}`))
	lock := PicoLock{Format: 2, ContentHash: "53e251eda276e37b819dd47aaa561f8b", ComposerLock: "sha256-AAA=", ComposerJSON: "sha256-BBB=", Packages: []Locked{
		{Name: "acme/lib", Version: "1.1.0",
			Dist:      Origin{Type: "zip", URL: "https://example.test/lib.zip", Reference: "4f2a", Shasum: "0123"},
			Source:    Origin{Type: "git", URL: "https://example.test/lib.git", Reference: "4f2a"},
			Integrity: "sha256-CCC=", Require: links("php", ">=8.1", "acme/dep", "^1.1"),
			Extras: phpjson.Value{Kind: '{', Keys: []string{"conflict", "replace", "dist-shasum"}, Values: []phpjson.Value{links("acme/old", "<7.4.15|>=8.0,<8.0.15"), links("acme/legacy", "self.version"), str("0123")}}},
		{Name: "acme/split", Version: "dev-main",
			Dist:    Origin{Type: "tar", URL: "https://example.test/a b.tar#frag", Reference: "aaa"},
			Source:  Origin{Type: "hg", URL: "https://example.test/split", Reference: "bbb"},
			Require: long, Extras: phpjson.Value{Kind: '{'}},
		{Name: "acme/path", Version: "dev-main", Dist: Origin{Type: "path", URL: "../my lib", Reference: "ccc"},
			Require: links(), Extras: phpjson.Value{Kind: '{', Keys: []string{"transport-options"}, Values: []phpjson.Value{transport}}},
		{Name: "acme/no-ref", Version: "1.0.0", Dist: Origin{Type: "zip", URL: "https://example.test/x.zip"}, Source: Origin{Type: "git", URL: "https://example.test/x.git", Reference: "ddd"},
			Require: links(), Extras: phpjson.Value{Kind: '{'}},
		{Name: "acme/tool", Version: "2.0.0", Dev: true, Dist: Origin{Type: "zip", URL: "https://example.test/tool.zip", Reference: "eee"},
			Require: links(), Extras: phpjson.Value{Kind: '{'}},
	}}
	encoded := lock.Encode()
	want := `# pico.lock: written by Pico. Do not edit.
format: 2
hash: 53e251eda276e37b819dd47aaa561f8b
composer-lock: sha256-AAA=
composer-json: sha256-BBB=

packages:
  acme/lib:
    version: 1.1.0
    ref: 4f2a
    dist: https://example.test/lib.zip
    source: https://example.test/lib.git
    integrity: sha256-CCC=
    require: {php: ">=8.1", acme/dep: ^1.1}
    conflict: {acme/old: "<7.4.15|>=8.0,<8.0.15"}
    replace: {acme/legacy: self.version}
    shasum: "0123"
  acme/split:
    version: dev-main
    dist-ref: aaa
    source-ref: bbb
    dist: tar https://example.test/a b.tar#frag
    source: hg https://example.test/split
    require:
`
	if !strings.HasPrefix(string(encoded), want) {
		t.Fatalf("encoded lock starts\n%s\nwant\n%s", encoded, want)
	}
	parsed, err := ParsePicoLock(encoded)
	if err != nil {
		t.Fatalf("%v\n%s", err, encoded)
	}
	if !reflect.DeepEqual(parsed, lock) {
		t.Errorf("round trip changed the lock:\n got %+v\nwant %+v\n%s", parsed, lock, encoded)
	}
	if !bytes.Equal(parsed.Encode(), encoded) {
		t.Error("encoding a parsed lock changed its bytes")
	}
	sameAsYAML(t, encoded)
}

// Any YAML reader must see the strings Pico wrote: values YAML would read as numbers, booleans or null,
// and values with indicators, are quoted.
func TestPicoLockQuotesValuesYAMLWouldRetype(t *testing.T) {
	values := []string{"1.10", "1.0", "1", "0x1F", "0o17", "1e3", "1_000", "190:20:30", ".inf", "-.5", "no", "on", "Off", "y", "~", "null", "true", "",
		"@dev", "*", "&a", "!tag", "|", ">=1.0", "- x", "a: b", "a #b", "#c", " lead", "trail ", "a\"b", "line\nbreak", "{x}", "[x]", "x,y", "? x", "%x", "`x", "'x'", "<<", "=", "dev-main", "1.0.0", "v2.3.4", "^8.2"}
	lock := PicoLock{Format: 2, ContentHash: "h"}
	for i, v := range values {
		lock.Packages = append(lock.Packages, Locked{Name: fmt.Sprintf("acme/p%02d", i), Version: v, Require: links("acme/dep", v), Extras: phpjson.Value{Kind: '{'}})
	}
	encoded := lock.Encode()
	parsed, err := ParsePicoLock(encoded)
	if err != nil {
		t.Fatalf("%v\n%s", err, encoded)
	}
	if !reflect.DeepEqual(parsed, lock) {
		t.Errorf("quoted values changed:\n%s", encoded)
	}
	sameAsYAML(t, encoded)
	for _, plain := range []string{"version: dev-main\n", "version: 1.0.0\n", "version: v2.3.4\n", "version: ^8.2\n"} {
		if !strings.Contains(string(encoded), plain) {
			t.Errorf("%q should be written without quotes", plain)
		}
	}
}

// sameAsYAML checks that a general YAML reader decodes the lock to the same strings as ParsePicoLock.
func sameAsYAML(t *testing.T, encoded []byte) {
	t.Helper()
	parsed, err := ParsePicoLock(encoded)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Format       int                       `yaml:"format"`
		Hash         string                    `yaml:"hash"`
		ComposerLock string                    `yaml:"composer-lock"`
		ComposerJSON string                    `yaml:"composer-json"`
		Packages     map[string]map[string]any `yaml:"packages"`
		Dev          map[string]map[string]any `yaml:"dev"`
	}
	if err := yaml.Unmarshal(encoded, &doc); err != nil {
		t.Fatalf("YAML reader: %v", err)
	}
	if doc.Format != 2 || doc.Hash != parsed.ContentHash || doc.ComposerLock != parsed.ComposerLock || doc.ComposerJSON != parsed.ComposerJSON {
		t.Errorf("YAML header %+v", doc)
	}
	for _, p := range parsed.Packages {
		section := doc.Packages
		if p.Dev {
			section = doc.Dev
		}
		fields := section[p.Name]
		if fields == nil {
			t.Errorf("YAML reader misses %s", p.Name)
			continue
		}
		if got, _ := fields["version"].(string); got != p.Version {
			t.Errorf("YAML reader sees %s version %#v, want %q", p.Name, fields["version"], p.Version)
		}
		require, _ := fields["require"].(map[string]any)
		for i, key := range p.Require.Keys {
			if got, ok := require[key].(string); !ok || got != p.Require.Values[i].Text {
				t.Errorf("YAML reader sees %s require %s %#v, want %q", p.Name, key, require[key], p.Require.Values[i].Text)
			}
		}
	}
}

func TestParsePicoLockRejects(t *testing.T) {
	valid := "format: 2\nhash: h\n\npackages:\n  acme/lib:\n    version: 1.0.0\n"
	if _, err := ParsePicoLock([]byte(valid)); err != nil {
		t.Fatalf("valid lock: %v", err)
	}
	cases := map[string]string{
		"format 1 JSON":        `{"format": 1, "content-hash": "h", "packages": {}}`,
		"unknown format":       strings.Replace(valid, "format: 2", "format: 3", 1),
		"no format":            strings.Replace(valid, "format: 2\n", "", 1),
		"unknown field":        valid + "    licence: MIT\n",
		"unknown header":       "colour: blue\n" + valid,
		"duplicate field":      valid + "    version: 1.0.1\n",
		"duplicate package":    valid + "dev:\n  acme/lib:\n    version: 1.0.0\n",
		"anchor":               strings.Replace(valid, "version: 1.0.0", "version: &v 1.0.0", 1),
		"alias":                strings.Replace(valid, "version: 1.0.0", "version: *v", 1),
		"tag":                  strings.Replace(valid, "version: 1.0.0", "version: !!str 1.0.0", 1),
		"retyped scalar":       strings.Replace(valid, "version: 1.0.0", "version: 1.10", 1),
		"trailing comment":     strings.Replace(valid, "version: 1.0.0", "version: 1.0.0 # pinned", 1),
		"tab indent":           strings.Replace(valid, "    version", "\tversion", 1),
		"odd indent":           strings.Replace(valid, "    version", "     version", 1),
		"list in place of map": strings.Replace(valid, "version: 1.0.0", "version: 1.0.0\n    require: [acme/dep]", 1),
		"merge conflict":       "<<<<<<< HEAD\n" + valid,
		"ref without origin":   valid + "    ref: abc\n",
	}
	for name, data := range cases {
		if _, err := ParsePicoLock([]byte(data)); err == nil {
			t.Errorf("%s: no error", name)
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

func TestSetComposerJSONDigest(t *testing.T) {
	cases := map[string]string{
		"# h\nformat: 2\nhash: abc\ncomposer-json: old\npackages:\n  - name: a/b\n": "# h\nformat: 2\nhash: abc\ncomposer-json: new\npackages:\n  - name: a/b\n",
		"# h\nformat: 2\nhash: abc\ncomposer-lock: x\npackages:\n":                  "# h\nformat: 2\nhash: abc\ncomposer-lock: x\ncomposer-json: new\npackages:\n",
		"# h\nformat: 2\nhash: abc\n":                                               "# h\nformat: 2\nhash: abc\ncomposer-json: new\n",
	}
	for in, want := range cases {
		got := string(SetComposerJSONDigest([]byte(in), "new"))
		if got != want {
			t.Errorf("%q:\n got %q\nwant %q", in, got, want)
		}
		if ComposerJSONDigest([]byte(got)) != "new" {
			t.Errorf("%q: digest not read back", got)
		}
	}
}
