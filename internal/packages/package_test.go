package packages

import (
	"slices"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

func TestRootAliasSetLinksPinsSelfVersion(t *testing.T) {
	config, err := phpjson.Decode([]byte(`{"name": "acme/app", "version": "dev-main", "extra": {"branch-alias": {"dev-main": "2.x-dev"}}}`), true)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := Loader{}.Load(config.(*phpjson.Array), KindRoot)
	if err != nil {
		t.Fatal(err)
	}
	alias, ok := pkg.(*Alias)
	if !ok {
		t.Fatalf("Load returned %T, want *Alias", pkg)
	}
	requires, err := ParseLinks("acme/app", "dev-main", Require, phpjson.Pair("acme/lib", "self.version"))
	if err != nil {
		t.Fatal(err)
	}
	replaces, err := ParseLinks("acme/app", "dev-main", Replace, phpjson.Pair("acme/old", "self.version"))
	if err != nil {
		t.Fatal(err)
	}
	alias.SetLinks(Require, requires)
	alias.SetLinks(Replace, replaces)

	if got := alias.Links(Require)[0].Constraint.String(); got != "== 2.9999999.9999999.9999999-dev" {
		t.Errorf("alias require = %s", got)
	}
	if !alias.HasSelfVersionRequires {
		t.Error("HasSelfVersionRequires is false")
	}
	if got := alias.AliasOf().Links(Require)[0].Constraint.String(); got != "== dev-main" {
		t.Errorf("aliased package require = %s", got)
	}
	var replaced []string
	for _, link := range alias.Links(Replace) {
		replaced = append(replaced, link.PrettyConstraint)
	}
	if want := []string{"self.version", "2.x-dev"}; !slices.Equal(replaced, want) {
		t.Errorf("alias replaces = %v, want %v", replaced, want)
	}
	if got, want := alias.Names(false), []string{"acme/app", "acme/old"}; !slices.Equal(got, want) {
		t.Errorf("Names = %v, want %v", got, want)
	}
}

func TestLoadPackagesRejectsNonStringConstraints(t *testing.T) {
	config, err := phpjson.Decode([]byte(`{"name": "a/b", "version": "1.0", "require": {"c/d": 5}}`), true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Loader{}.LoadPackages([]*phpjson.Array{config.(*phpjson.Array)})
	if want := "Link constraint in a/b requires > c/d should be a string, got int"; err == nil || err.Error() != want {
		t.Errorf("error %v, want %s", err, want)
	}
}
