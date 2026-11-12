package resolve

import (
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/repository"
)

// RepositorySet::getProviders merges with array_merge, so a provider name found in two repositories is listed once.
func TestRepositorySetProvidersListsEachNameOnce(t *testing.T) {
	first, _ := repository.NewArray()
	second, _ := repository.NewArray()
	provider, lockedProvider, other := testPackage(t, "d/d", "1.2.0"), testPackage(t, "d/d", "dev-main"), testPackage(t, "e/e", "1.0.0")
	for _, pkg := range []*packages.Package{provider, lockedProvider, other} {
		setLinks(pkg, packages.Provide, link(pkg.Name(), "a/a", vc(t, "==", "1.0.0"), packages.Provide))
	}
	if err := first.AddPackage(provider); err != nil {
		t.Fatal(err)
	}
	for _, pkg := range []*packages.Package{other, lockedProvider} {
		if err := second.AddPackage(pkg); err != nil {
			t.Fatal(err)
		}
	}
	set := NewRepositorySet("dev", nil, nil, nil, nil, nil)
	for _, repo := range []*repository.Array{first, second} {
		if err := set.AddRepository(repo); err != nil {
			t.Fatal(err)
		}
	}

	providers, err := set.Providers("a/a")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range providers {
		names = append(names, p.Name)
	}
	if len(names) != 2 || names[0] != "d/d" || names[1] != "e/e" {
		t.Errorf("providers %v, want [d/d e/e]", names)
	}
}
