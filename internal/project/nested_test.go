package project

import (
	"encoding/json"
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/script"
)

func TestFixedRepositoryBuildsAliasesOverTheirPackages(t *testing.T) {
	var fixed script.FixedRepository
	err := json.Unmarshal([]byte(`{"installed": true, "packages": [
		{"aliasOf": 2, "version": "1.0.9999999.9999999-dev", "prettyVersion": "1.0.x-dev"},
		{"dump": {"name": "acme/lib", "version": "1.2.0.0", "version_normalized": "1.2.0.0"}},
		{"dump": {"name": "acme/edge", "version": "dev-main", "version_normalized": "dev-main",
			"extra": {"branch-alias": {"dev-main": "1.x-dev"}}}, "hidden": true}
	]}`), &fixed)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := fixedRepository(&fixed)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := repo.(*repository.InstalledArray); !ok {
		t.Fatalf("repository is %T, want an installed array", repo)
	}
	pkgs, err := repo.Packages()
	if err != nil {
		t.Fatal(err)
	}
	// Adding the alias adds the package it aliases after it, as ArrayRepository::addPackage does.
	if len(pkgs) != 3 {
		t.Fatalf("got %d packages, want the alias, acme/edge and acme/lib", len(pkgs))
	}
	alias, ok := pkgs[0].(*packages.Alias)
	if !ok || alias.PrettyVersion() != "1.0.x-dev" || alias.AliasOf() != pkgs[1] {
		t.Fatalf("first package is %T %s, want the 1.0.x-dev alias of the second", pkgs[0], pkgs[0].PrettyVersion())
	}
	if pkgs[2].Name() != "acme/lib" {
		t.Fatalf("third package is %s, want acme/lib", pkgs[2].Name())
	}
}

func TestTemporaryConstraintsKeepThePluginsNamesAndOrder(t *testing.T) {
	reqs, err := temporaryConstraints([]byte(`{"Acme/B": "^2.0", "acme/a": ">=1.0"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(reqs) != 2 || reqs[0].Name != "Acme/B" || reqs[1].Name != "acme/a" {
		t.Fatalf("got %+v, want Acme/B then acme/a", reqs)
	}
	if _, err := temporaryConstraints([]byte(`{"acme/a": "[>= 1.0.0.0]"}`)); err == nil {
		t.Fatal("a constraint without a pretty string parsed")
	}
}
