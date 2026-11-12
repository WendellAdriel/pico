package resolve

import (
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// Ported from Composer's TransactionTest.

type transactionStep struct {
	job     string
	pkg, to packages.Interface
}

func TestTransactionGenerationAndSorting(t *testing.T) {
	packageA := testPackage(t, "a/a", "dev-master")
	packageAAlias := testAlias(t, packageA, "1.0.x-dev")
	packageB := testPackage(t, "b/b", "1.0.0")
	packageE := testPackage(t, "e/e", "dev-foo")
	packageEAlias := testAlias(t, packageE, "1.0.x-dev")
	packageC := testPackage(t, "c/c", "1.0.0")
	present := []packages.Interface{packageA, packageAAlias, packageB, packageE, packageEAlias, packageC}

	packageBNew := testPackage(t, "b/b", "2.1.3")
	packageD := testPackage(t, "d/d", "1.2.3")
	packageF := testPackage(t, "f/f", "1.0.0")
	packageFAlias1 := testAlias(t, packageF, "dev-foo")
	packageG := testPackage(t, "g/g", "1.0.0")
	packageA0First := testPackage(t, "a0/first", "1.2.3")
	packageFAlias2 := testAlias(t, packageF, "dev-bar")
	plugin := testPackage(t, "x/plugin", "1.0.0")
	plugin2Dep := testPackage(t, "x/plugin2-dep", "1.0.0")
	plugin2 := testPackage(t, "x/plugin2", "1.0.0")
	dlModifying := testPackage(t, "x/downloads-modifying", "1.0.0")
	dlModifying2Dep := testPackage(t, "x/downloads-modifying2-dep", "1.0.0")
	dlModifying2 := testPackage(t, "x/downloads-modifying2", "1.0.0")
	result := []packages.Interface{
		packageA, packageAAlias, packageBNew, packageD, packageF, packageFAlias1, packageG, packageA0First,
		packageFAlias2, plugin, plugin2Dep, plugin2, dlModifying, dlModifying2Dep, dlModifying2,
	}

	plugin.Type = "composer-installer"
	for _, pluginPackage := range []*packages.Package{plugin2, dlModifying, dlModifying2} {
		pluginPackage.Type = "composer-plugin"
	}
	setLinks(plugin2, packages.Require, link("x/plugin2", "x/plugin2-dep", vc(t, "=", "1.0.0"), packages.Require))
	setLinks(dlModifying2, packages.Require, link("x/downloads-modifying2", "x/downloads-modifying2-dep", vc(t, "=", "1.0.0"), packages.Require))
	dlModifying.Extra = phpjson.Pair("plugin-modifies-downloads", true)
	dlModifying2.Extra = phpjson.Pair("plugin-modifies-downloads", true)
	setLinks(packageD, packages.Require,
		link("d/d", "f/f", vc(t, ">", "0.2"), packages.Require),
		link("d/d", "g/provider", vc(t, ">", "0.2"), packages.Require),
	)
	setLinks(packageG, packages.Provide, link("g/g", "g/provider", vc(t, "==", "1.0.0"), packages.Provide))

	transaction, err := NewTransaction(present, result)
	if err != nil {
		t.Fatal(err)
	}
	checkTransactionOperations(t, transaction, []transactionStep{
		{job: "uninstall", pkg: packageC},
		{job: "uninstall", pkg: packageE},
		{job: "markAliasUninstalled", pkg: packageEAlias},
		{job: "install", pkg: dlModifying},
		{job: "install", pkg: dlModifying2Dep},
		{job: "install", pkg: dlModifying2},
		{job: "install", pkg: plugin},
		{job: "install", pkg: plugin2Dep},
		{job: "install", pkg: plugin2},
		{job: "install", pkg: packageA0First},
		{job: "update", pkg: packageB, to: packageBNew},
		{job: "install", pkg: packageG},
		{job: "install", pkg: packageF},
		{job: "markAliasInstalled", pkg: packageFAlias2},
		{job: "markAliasInstalled", pkg: packageFAlias1},
		{job: "install", pkg: packageD},
	})
}

func TestTransactionRejectsInvalidPackages(t *testing.T) {
	invalid := testPackage(t, "a/../../b", "1.0.0")
	if _, err := NewTransaction([]packages.Interface{invalid}, nil); err == nil {
		t.Error("an invalid present package was accepted")
	}
	if _, err := NewTransaction(nil, []packages.Interface{invalid}); err == nil {
		t.Error("an invalid result package was accepted")
	}
}

func checkTransactionOperations(t *testing.T, transaction *Transaction, expected []transactionStep) {
	t.Helper()
	var got []transactionStep
	for _, operation := range transaction.Operations() {
		if update, ok := operation.(UpdateOperation); ok {
			got = append(got, transactionStep{job: "update", pkg: update.Initial, to: update.Target})
			continue
		}
		got = append(got, transactionStep{job: operation.Type(), pkg: operationPackage(operation)})
	}
	if len(got) != len(expected) {
		t.Fatalf("got %d operations, want %d: %v", len(got), len(expected), got)
	}
	for i := range expected {
		if got[i] != expected[i] {
			t.Errorf("operation %d: got %s %v, want %s %v", i, got[i].job, got[i].pkg, expected[i].job, expected[i].pkg)
		}
	}
}
