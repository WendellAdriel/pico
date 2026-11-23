package manifest

import "testing"

func TestLocateFindsTheYAMLLine(t *testing.T) {
	yaml := []byte(`name: acme/app

php: ^8.2
extensions: [intl]

dependencies:
  acme/lib: ^1.0
  acme/lib.extra: ^2.0

autoload:
  App\: app/

repositories:
  - https://repo.test
  - vcs: https://g.test/x

config:
  allow-plugins: [pestphp/pest-plugin]
`)
	for property, want := range map[string]int{
		"name":                   1,
		"require.php":            3,
		"require.ext-intl":       4,
		"require.ext-mbstring":   4,
		"require.acme/lib":       7,
		"require.acme/lib.extra": 8,
		"require.acme/missing":   6,
		"autoload.psr-4":         10,
		`autoload.psr-4.App\`:    11,
		"repositories.1":         15,
		"config.allow-plugins.pestphp/pest-plugin": 18,
		"description": 0,
	} {
		if got := Locate(yaml, property); got != want {
			t.Errorf("%s: line %d, want %d", property, got, want)
		}
	}
}
