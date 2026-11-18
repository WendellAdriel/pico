package resolve

import (
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/version"
)

// The cases of Composer's VersionSelectorTest::provideRecommendedRequireVersionPackages.
func TestFindRecommendedRequireVersion(t *testing.T) {
	tests := []struct {
		prettyVersion, want, branchAlias, name string
	}{
		{"1.2.1", "^1.2", "", ""},
		{"1.2", "^1.2", "", ""},
		{"v1.2.1", "^1.2", "", ""},
		{"3.1.2-pl2", "^3.1", "", ""},
		{"3.1.2-patch", "^3.1", "", ""},
		{"2.0-beta.1", "^2.0@beta", "", ""},
		{"3.1.2-alpha5", "^3.1@alpha", "", ""},
		{"3.0-RC2", "^3.0@RC", "", ""},
		{"0.1.0", "^0.1.0", "", ""},
		{"0.1.3", "^0.1.3", "", ""},
		{"0.0.3", "^0.0.3", "", ""},
		{"0.0.3-alpha", "^0.0.3@alpha", "", ""},
		{"0.0.3.4-alpha", "^0.0.3@alpha", "", ""},
		{"3.0.0.2-RC2", "^3.0@RC", "", ""},
		{"1.2.1.1020402", "^1.2", "", ""},
		{"v20121020", "v20121020", "", ""},
		{"v20121020.2", "v20121020.2", "", ""},
		{"dev-master", "dev-master", "", ""},
		{"3.1.2-dev", "3.1.2-dev", "", ""},
		{"dev-master", "^2.1@dev", "2.1.x-dev", ""},
		{"dev-master", "^2.1@dev", "2.1-dev", ""},
		{"dev-master", "^2.1@dev", "2.1.3.x-dev", ""},
		{"dev-master", "^2.0@dev", "2.x-dev", ""},
		{"dev-master", "^0.3.0@dev", "0.3.x-dev", ""},
		{"dev-master", "^0.0.3@dev", "0.0.3.x-dev", ""},
		{"dev-master", "dev-master", version.DefaultBranchAlias, ""},
		{"3.x-dev", "^3.0@dev", "3.0.x-dev", ""},
		{"3.x-dev", "^3.0@dev", "3.0-dev", ""},
		{"8.3.4", "*", "", "ext-filter"},
		{"3.0.5", "^3.0", "", "ext-xdebug"},
	}
	selector := &VersionSelector{PHPVersion: "8.3.4"}
	for _, test := range tests {
		name := test.name
		if name == "" {
			name = "foo/bar"
		}
		config := phpjson.NewArray()
		config.SetString("name", name)
		config.SetString("version", test.prettyVersion)
		if test.branchAlias != "" {
			aliases := phpjson.NewArray()
			aliases.SetString(test.prettyVersion, test.branchAlias)
			extra := phpjson.NewArray()
			extra.SetString("branch-alias", aliases)
			config.SetString("extra", extra)
		}
		loaded, err := packages.Loader{}.Load(config, packages.KindComplete)
		if err != nil {
			t.Fatal(err)
		}
		pkg := packages.Interface(loaded.Data())
		if got := selector.FindRecommendedRequireVersion(pkg); got != test.want {
			t.Errorf("%s %s (alias %q) gave %q, want %q", name, test.prettyVersion, test.branchAlias, got, test.want)
		}
	}
}
