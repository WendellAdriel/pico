package manifest

import (
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

// A command's change to composer.json reaches pico.yaml without touching the text of entries it left alone.
func TestUpdateKeepsCommentsAndLayout(t *testing.T) {
	original := `# The app.
name: acme/app

php: 8.2

# What the app needs.
dependencies:
    # The framework.
    laravel/framework: ^11.0   # pinned for now
    acme/old: ^1.0

dev-autoload:
  Tests\: tests/

scripts:
  test: pest # run the suite
`
	cases := map[string]struct{ json, want string }{
		"require adds a package": {
			`{"name": "acme/app", "require": {"php": "8.2", "laravel/framework": "^11.0", "acme/old": "^1.0", "acme/new": "^2.0"}, "autoload-dev": {"psr-4": {"Tests\\": "tests/"}}, "scripts": {"test": "pest"}}`,
			`# The app.
name: acme/app

php: 8.2

# What the app needs.
dependencies:
    # The framework.
    laravel/framework: ^11.0   # pinned for now
    acme/old: ^1.0
    acme/new: ^2.0

dev-autoload:
  Tests\: tests/

scripts:
  test: pest # run the suite
`,
		},
		"remove drops a package": {
			`{"name": "acme/app", "require": {"php": "8.2", "laravel/framework": "^11.0"}, "autoload-dev": {"psr-4": {"Tests\\": "tests/"}}, "scripts": {"test": "pest"}}`,
			`# The app.
name: acme/app

php: 8.2

# What the app needs.
dependencies:
    # The framework.
    laravel/framework: ^11.0   # pinned for now

dev-autoload:
  Tests\: tests/

scripts:
  test: pest # run the suite
`,
		},
		"a changed constraint and a new section": {
			`{"name": "acme/app", "require": {"php": "8.2", "laravel/framework": "^12.0", "acme/old": "^1.0"}, "require-dev": {"pestphp/pest": "^3.0"}, "autoload-dev": {"psr-4": {"Tests\\": "tests/"}}, "scripts": {"test": "pest"}}`,
			`# The app.
name: acme/app

php: 8.2

# What the app needs.
dependencies:
    # The framework.
    laravel/framework: ^12.0
    acme/old: ^1.0

dev-dependencies:
  pestphp/pest: ^3.0

dev-autoload:
  Tests\: tests/

scripts:
  test: pest # run the suite
`,
		},
	}
	for name, c := range cases {
		data, _ := phpjson.Parse([]byte(c.json))
		json := append(phpjson.EncodePretty(data), '\n')
		got, err := Update([]byte(original), json)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if string(got) != c.want {
			t.Errorf("%s:\n got:\n%s\nwant:\n%s", name, got, c.want)
		}
	}
}

// When the merge cannot keep composer.json's data or order, Update converts afresh.
func TestUpdateFallsBackToAFreshConversion(t *testing.T) {
	original := "dependencies: {b/b: ^1.0, a/a: ^1.0}\n"
	json := []byte("{\n    \"require\": {\n        \"a/a\": \"^1.0\",\n        \"b/b\": \"^1.0\"\n    }\n}\n")
	got, err := Update([]byte(original), json)
	want, _ := ToYAML(json)
	if err != nil || string(got) != string(want) {
		t.Errorf("got %q, %v; want %q", got, err, want)
	}
}
