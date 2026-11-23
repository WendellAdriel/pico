package manifest

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/jsonschema"
	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
)

// Each shorthand in both directions, and the fallbacks that keep Composer's form. The JSON is written in
// the order ToJSON writes, so both directions compare bytes.
func TestManifestShorthands(t *testing.T) {
	cases := map[string]struct{ json, yaml string }{
		"php and extensions": {
			`{"require": {"php": "^8.2", "ext-intl": "*", "ext-mbstring": "*", "acme/lib": "^1.0"}}`,
			"php: ^8.2\nextensions: [intl, mbstring]\n\ndependencies:\n  acme/lib: ^1.0\n",
		},
		"extension with a constraint": {
			`{"require": {"ext-intl": "^2.0", "ext-mbstring": "*"}}`,
			"extensions:\n  intl: ^2.0\n  mbstring: \"*\"\n",
		},
		"php after a package stays in dependencies": {
			`{"require": {"acme/lib": "^1.0", "php": "^8.2"}}`,
			"dependencies:\n  acme/lib: ^1.0\n  php: ^8.2\n",
		},
		"empty require": {`{"require": {}}`, "dependencies: {}\n"},
		"require-dev keeps php": {
			`{"require-dev": {"php": "^8.2", "acme/tool": "^2.0"}}`,
			"dev-dependencies:\n  php: ^8.2\n  acme/tool: ^2.0\n",
		},
		"stability, stable kept when written": {
			`{"minimum-stability": "stable", "prefer-stable": true}`,
			"stability: stable\nprefer-stable: true\n",
		},
		"psr-4 prefixes in the autoload map": {
			`{"autoload": {"psr-4": {"App\\": "app/", "Lib\\": ["src/", "lib/"]}, "classmap": ["database/"]}, "autoload-dev": {"psr-4": {"Tests\\": "tests/"}}}`,
			"autoload:\n  App\\: app/\n  Lib\\: [src/, lib/]\n  classmap: [database/]\n\ndev-autoload:\n  Tests\\: tests/\n",
		},
		"empty psr-4 prefix keeps psr-4": {
			`{"autoload": {"psr-4": {"": "src/"}}}`,
			"autoload:\n  psr-4:\n    \"\": src/\n",
		},
		"repositories": {
			`{"repositories": [{"type": "composer", "url": "https://nova.laravel.com"}, {"type": "path", "url": "../lib"}, {"type": "vcs", "url": "https://example.test/a.git"}, {"packagist.org": false}, {"type": "composer", "url": "https://x.test", "canonical": false}]}`,
			"repositories:\n  - https://nova.laravel.com\n  - path: ../lib\n  - vcs: https://example.test/a.git\n  - packagist.org: false\n  - type: composer\n    url: https://x.test\n    canonical: false\n",
		},
		"named repositories": {
			`{"repositories": {"nova": {"type": "composer", "url": "https://nova.laravel.com"}}}`,
			"repositories:\n  nova: https://nova.laravel.com\n",
		},
		"allow-plugins list": {
			`{"config": {"allow-plugins": {"pestphp/pest-plugin": true, "php-http/discovery": true}}}`,
			"config:\n  allow-plugins: [pestphp/pest-plugin, php-http/discovery]\n",
		},
		"allow-plugins with false keeps the map": {
			`{"config": {"allow-plugins": {"a/b": true, "c/d": false}}}`,
			"config:\n  allow-plugins:\n    a/b: true\n    c/d: false\n",
		},
		"authors": {
			`{"authors": [{"name": "Taylor Otwell", "email": "taylor@laravel.com", "homepage": "https://laravel.com"}, {"name": "Jane"}, {"name": "Ann", "role": "Developer"}]}`,
			"authors:\n  - Taylor Otwell <taylor@laravel.com> (https://laravel.com)\n  - Jane\n  - name: Ann\n    role: Developer\n",
		},
		"types": {
			`{"version": "1.0", "config": {"process-timeout": 600}, "extra": {"n": 1.5, "on": true, "none": null, "o": {}, "a": [], "s": "yes"}}`,
			"version: \"1.0\"\n\nconfig:\n  process-timeout: 600\n\nextra:\n  \"n\": 1.5\n  \"on\": true\n  none: null\n  o: {}\n  a: []\n  s: \"yes\"\n",
		},
	}
	for name, c := range cases {
		data, _ := phpjson.Parse([]byte(c.json))
		json := string(phpjson.EncodePretty(data)) + "\n"
		gotYAML, err := ToYAML([]byte(json))
		if err != nil {
			t.Errorf("%s: ToYAML: %v", name, err)
			continue
		}
		if string(gotYAML) != c.yaml {
			t.Errorf("%s: ToYAML\n got %q\nwant %q", name, gotYAML, c.yaml)
		}
		gotJSON, err := ToJSON([]byte(c.yaml))
		if err != nil || string(gotJSON) != json {
			t.Errorf("%s: ToJSON %v\n got %s\nwant %s", name, err, gotJSON, json)
		}
	}
}

// Hand-written pico.yaml values that Composer needs as strings stay strings.
func TestManifestKeepsTypes(t *testing.T) {
	got, err := ToJSON([]byte("php: 8.2\ndependencies:\n  acme/lib: 1.10\n  acme/two: \"1.0\"\nextra:\n  float: 1.10\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n    \"require\": {\n        \"php\": \"8.2\",\n        \"acme/lib\": \"1.10\",\n        \"acme/two\": \"1.0\"\n    },\n    \"extra\": {\n        \"float\": 1.10\n    }\n}\n"
	if string(got) != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	for _, bad := range []string{"extra: {n: 0x1F}\n", "extra: {n: .inf}\n", "require: {a/b: ^1.0}\n", "autoload-dev: {}\n", "- a\n", "a: &x 1\nb: *x\n"} {
		if _, err := ToJSON([]byte(bad)); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
	if _, err := ToYAML([]byte(`{"dependencies": {}}`)); err == nil {
		t.Error("a composer.json key that pico.yaml uses for something else was accepted")
	}
}

// Every composer.json in the corpus converts to pico.yaml and back with the same data and content hash,
// and converting again gives the same pico.yaml bytes.
func TestManifestRoundTrip(t *testing.T) {
	corpus := map[string][]byte{}
	for _, pattern := range []string{"../../tests/parity/testdata/*/*/composer.json", "../../tests/parity/testdata/*/*/*/composer.json", "../../benchmarks/workloads/*/composer.json"} {
		paths, _ := filepath.Glob(pattern)
		for _, path := range paths {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			corpus[path] = data
		}
	}
	// PICO_MANIFEST_CORPUS adds manifests that can't be committed, such as private projects, as a list of paths.
	for _, path := range filepath.SplitList(os.Getenv("PICO_MANIFEST_CORPUS")) {
		data, err := os.ReadFile(path) // #nosec G304 G703 -- a path the developer chose.
		if err != nil {
			t.Fatal(err)
		}
		corpus[path] = data
	}
	for path, data := range testphp.SourceFiles(t, "tests/Composer/Test") {
		if filepath.Base(path) == "composer.json" {
			corpus["composer:"+path] = data
		}
	}
	converted := 0
	for name, data := range corpus {
		decoded, err := phpjson.Decode(data, false)
		if err != nil || !bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
			continue
		}
		yaml, err := ToYAML(data)
		if err != nil {
			if jsonschema.Validate(decoded, jsonschema.Lax) == nil {
				t.Errorf("%s: a valid composer.json does not convert: %v", name, err)
			}
			continue
		}
		converted++
		back, err := ToJSON(yaml)
		if err != nil {
			t.Errorf("%s: ToJSON: %v", name, err)
			continue
		}
		original, _ := phpjson.Parse(data)
		generated, _ := phpjson.Parse(back)
		if !sameData(original, generated) {
			t.Errorf("%s: data changed", name)
		}
		hashA, _ := lock.ContentHash(data)
		hashB, _ := lock.ContentHash(back)
		if hashA != hashB {
			t.Errorf("%s: content hash changed", name)
		}
		if again, err := ToYAML(back); err != nil || !bytes.Equal(again, yaml) {
			t.Errorf("%s: pico.yaml is not canonical: %v\n%s\n---\n%s", name, err, yaml, again)
		}
		if same, err := Update(yaml, back); err != nil || !bytes.Equal(same, yaml) {
			t.Errorf("%s: Update without a change rewrites pico.yaml: %v", name, err)
		}
		decodedBack, _ := phpjson.Decode(back, false)
		if strings.Join(jsonschema.Validate(decoded, jsonschema.Lax), "\n") != strings.Join(jsonschema.Validate(decodedBack, jsonschema.Lax), "\n") {
			t.Errorf("%s: the generated composer.json validates differently", name)
		}
	}
	if converted < 40 {
		t.Fatalf("only %d of %d corpus files converted", converted, len(corpus))
	}
	t.Logf("%d of %d corpus files converted", converted, len(corpus))
}
