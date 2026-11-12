package resolve

import (
	"slices"
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

func TestPoolOptimizerFixtures(t *testing.T) {
	known := map[string]bool{"TEST": true, "REQUEST": true, "POOL-BEFORE": true, "POOL-AFTER": true}
	for _, f := range loadFixtures(t, dependencyResolverFixtures+"/pooloptimizer", known) {
		t.Run(f.name, func(t *testing.T) { runPoolOptimizerFixture(t, f) })
	}
}

func runPoolOptimizerFixture(t *testing.T, f fixture) {
	request := NewRequest(nil)
	data := decodeSection(t, f, "REQUEST").(*phpjson.Array)
	if locked, ok := data.GetString("locked"); ok {
		for _, raw := range arrayValues(locked) {
			request.LockPackage(loadDefaultPackage(t, raw))
		}
	}
	if fixed, ok := data.GetString("fixed"); ok {
		for _, raw := range arrayValues(fixed) {
			request.FixPackage(loadDefaultPackage(t, raw))
		}
	}
	requires, _ := data.GetString("require")
	for _, key := range requires.(*phpjson.Array).Keys() {
		constraint, _ := requires.(*phpjson.Array).Get(key)
		if err := request.RequireName(key.String(), parseConstraint(t, constraint.(string))); err != nil {
			t.Fatal(err)
		}
	}
	preferStable, _ := data.GetString("preferStable")
	preferLowest, _ := data.GetString("preferLowest")

	pool := NewPool(loadPoolSection(t, f, "POOL-BEFORE"), nil)
	optimized := NewPoolOptimizer(NewDefaultPolicy(phpjson.Truthy(preferStable), phpjson.Truthy(preferLowest), nil)).Optimize(request, pool)

	want := describeOptimizerPackages(loadPoolSection(t, f, "POOL-AFTER"))
	if got := describeOptimizerPackages(optimized.Packages()); !slices.Equal(got, want) {
		t.Errorf("%s\n got  %v\n want %v", f.sections["TEST"], got, want)
	}
}

func loadDefaultPackage(t *testing.T, data any) packages.Interface {
	t.Helper()
	pkg, err := packages.Loader{}.Load(data.(*phpjson.Array), packages.KindComplete)
	if err != nil {
		t.Fatal(err)
	}
	return pkg
}

// loadPoolSection loads a package list, adding the aliased package after each branch alias.
func loadPoolSection(t *testing.T, f fixture, section string) []packages.Interface {
	var pkgs []packages.Interface
	for _, raw := range arrayValues(decodeSection(t, f, section)) {
		pkg := loadDefaultPackage(t, raw)
		pkgs = append(pkgs, pkg)
		if alias, ok := pkg.(*packages.Alias); ok {
			pkgs = append(pkgs, alias.AliasOf())
		}
	}
	return pkgs
}

func describeOptimizerPackages(pkgs []packages.Interface) []string {
	described := make([]string, 0, len(pkgs))
	for _, pkg := range pkgs {
		label := pkg.Name() + "@" + pkg.Version()
		if alias, ok := pkg.(*packages.Alias); ok {
			label += " (alias of " + alias.AliasOf().Version() + ")"
		}
		described = append(described, label)
	}
	slices.Sort(described)
	return described
}
