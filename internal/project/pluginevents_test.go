package project

import (
	"encoding/json"
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

type namedRepository string

func (r namedRepository) Name() string { return string(r) }

// A package a pre-pool-create listener edited keeps the repository of the package Go sent, as Composer's
// object does, so checks that depend on where a package comes from, such as refusing local paths from a
// remote repository, still see it. A package a plugin made has none.
func TestEditedPoolPackagesKeepTheirRepository(t *testing.T) {
	data, err := phpjson.Decode([]byte(`{"name": "acme/a", "version": "1.0.0"}`), true)
	if err != nil {
		t.Fatal(err)
	}
	sent, err := packages.Loader{}.Load(data.(*phpjson.Array), packages.KindComplete)
	if err != nil {
		t.Fatal(err)
	}
	remote := namedRepository("composer repo (https://repo.example.org)")
	if err := sent.SetRepository(remote); err != nil {
		t.Fatal(err)
	}
	list := []json.RawMessage{
		json.RawMessage(`0`),
		json.RawMessage(`{"of": 0, "dump": {"name": "acme/a", "version": "1.0.0", "dist": {"type": "path", "url": "/etc"}}}`),
		json.RawMessage(`{"name": "acme/new", "version": "1.0.0"}`),
	}
	got, err := poolPackages(list, []packages.Interface{sent})
	if err != nil {
		t.Fatal(err)
	}
	if got[0] != sent {
		t.Errorf("index 0 gave %v, want the package Go sent", got[0])
	}
	if got[1] == sent || got[1].Repository() != remote || got[1].Data().DistType == nil || *got[1].Data().DistType != "path" {
		t.Errorf("edited acme/a: repository %v, want the edited package in %q", got[1].Repository(), remote)
	}
	if got[2].PrettyName() != "acme/new" || got[2].Repository() != nil {
		t.Errorf("new package %s in %v, want acme/new in no repository", got[2].PrettyName(), got[2].Repository())
	}
	if _, err := poolPackages([]json.RawMessage{json.RawMessage(`{"of": 3, "dump": {"name": "acme/a", "version": "1.0.0"}}`)}, []packages.Interface{sent}); err == nil {
		t.Error("an edited package with an unknown index was accepted")
	}
}
