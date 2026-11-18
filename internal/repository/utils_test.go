package repository

import (
	"slices"
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/testphp"
)

// FilterRequiredPackages follows requirements, provides and replaces, and cycles as Composer does, and
// keeps the packages in their given order.
func TestFilterRequiredPackagesMatchesComposer(t *testing.T) {
	configs := []string{
		`{"name": "z/last", "version": "1.0.0"}`,
		`{"name": "a/lib", "version": "1.0.0", "require": {"a/dep": "*", "virtual/thing": "*"}}`,
		`{"name": "a/dep", "version": "1.0.0", "require": {"a/lib": "*"}, "require-dev": {"a/devonly": "*"}}`,
		`{"name": "a/provider", "version": "1.0.0", "provide": {"virtual/thing": "1.0"}}`,
		`{"name": "a/devonly", "version": "1.0.0"}`,
		`{"name": "a/tool", "version": "1.0.0", "require": {"z/last": "*"}}`,
		`{"name": "a/replacer", "version": "1.0.0", "replace": {"a/old": "1.0"}}`,
	}
	root := `{"name": "root/app", "version": "1.0.0", "require": {"a/lib": "*", "a/old": "*"}, "require-dev": {"a/tool": "*"}}`
	repo := loadArrayRepo(t, configs)
	pkgs, err := repo.Packages()
	if err != nil {
		t.Fatal(err)
	}
	requirer, err := packages.Loader{}.Load(mustDecode(t, root), packages.KindComplete)
	if err != nil {
		t.Fatal(err)
	}
	for _, includeDev := range []bool{false, true} {
		var want []string
		testphp.Composer(t, `
			$loader = new Composer\Package\Loader\ArrayLoader();
			$packages = array_map(fn ($c) => $loader->load(json_decode($c, true)), $input['configs']);
			$root = $loader->load(json_decode($input['root'], true));
			$out = [];
			foreach (Composer\Repository\RepositoryUtils::filterRequiredPackages($packages, $root, $input['dev']) as $package) {
				$out[] = $package->getName();
			}
			echo json_encode($out);
		`, map[string]any{"configs": configs, "root": root, "dev": includeDev}, &want)
		var got []string
		for _, pkg := range FilterRequiredPackages(pkgs, requirer, includeDev) {
			got = append(got, pkg.Name())
		}
		if !slices.Equal(got, want) {
			t.Errorf("includeRequireDev %v: %v, Composer %v", includeDev, got, want)
		}
	}
}
