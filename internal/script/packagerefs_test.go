package script

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/resolve"
)

func TestPackageRefsSendEachDumpOncePerChange(t *testing.T) {
	lib := packages.New(packages.KindComplete, "acme/lib", "1.0.0.0", "1.0.0")
	helper := packages.New(packages.KindComplete, "acme/helper", "dev-main", "dev-main")
	alias := packages.NewAlias(helper, "1.0.9999999.9999999-dev", "1.0.x-dev")
	var refs packageRefs

	first := &EventData{Shared: &EventPackages{Local: []packages.Interface{lib},
		Operation: resolve.InstallOperation{Package: helper}, Operations: []resolve.Operation{
			resolve.InstallOperation{Package: helper}, resolve.MarkAliasInstalledOperation{Package: alias}}}}
	refs.encode(first)
	if got := sortedIDs(refs.take()); !slices.Equal(got, []int{1, 2}) {
		t.Fatalf("first event sent dumps %v, want 1 and 2", got)
	}
	if got := string(first.Operations[1]); got != `{"kind":"markAliasInstalled","package":{"alias":"1.0.9999999.9999999-dev","prettyAlias":"1.0.x-dev","ref":1,"rootAlias":false}}` {
		t.Errorf("alias operation = %s", got)
	}

	refs.encode(&EventData{Shared: &EventPackages{Local: []packages.Interface{lib, helper}}})
	if got := refs.take(); len(got) != 0 {
		t.Errorf("second event resent dumps %v", sortedIDs(got))
	}

	source := "dist"
	helper.InstallationSource = &source
	second := &EventData{Shared: &EventPackages{Local: []packages.Interface{lib, helper}}}
	refs.encode(second)
	if got := sortedIDs(refs.take()); !slices.Equal(got, []int{3}) {
		t.Errorf("after a change the event sent dumps %v, want a new number 3", got)
	}
	if got := string(second.Local[1]); got != `{"ref":3}` {
		t.Errorf("changed package = %s, want ref 3", got)
	}
}

func sortedIDs(dumps map[int]json.RawMessage) []int {
	var ids []int
	for id := range dumps {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}
