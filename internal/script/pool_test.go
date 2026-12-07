package script

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"runtime"
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

func TestEncodePoolSendsEachVersionAsChangesFromThePreviousOne(t *testing.T) {
	list := []packages.Interface{
		loadPackage(t, `{"name":"acme/lib","version":"1.0.0","autoload":{"psr-4":{"Acme\\Lib\\":"src/"}}}`),
		loadPackage(t, `{"name":"acme/other","version":"2.0.0"}`),
		loadPackage(t, `{"name":"acme/lib","version":"1.0.5","description":"Acme lib"}`),
		loadPackage(t, `{"name":"acme/lib","version":"1.1.0","description":"Acme lib, faster","keywords":["acme"],"require":{"php":">=7.2"}}`),
	}
	encoded := EncodePool(list)

	checkPool(t, list, encoded)
	if got := bytes.Count(encoded, []byte(`"name":"acme\/lib"`)); got != 1 {
		t.Errorf("acme/lib's unchanged name was sent %d times, want once", got)
	}
}

// A pool large enough to encode on several workers comes back in place order, each name's versions intact.
func TestEncodePoolKeepsPlacesAcrossWorkers(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(4))
	var list []packages.Interface
	for i := range 600 {
		name, minor := fmt.Sprintf("acme/p%d", i%50), i/50
		extra := ""
		if minor%3 == 1 {
			extra = fmt.Sprintf(`,"description":"p%d","require":{"acme/p%d":"^1.%d"}`, i%50, (i+1)%50, minor)
		}
		list = append(list, loadPackage(t, fmt.Sprintf(`{"name":%q,"version":"1.%d.0"%s}`, name, minor, extra)))
	}

	checkPool(t, list, EncodePool(list))
}

func checkPool(t *testing.T, list []packages.Interface, encoded json.RawMessage) {
	t.Helper()
	expanded := expandPool(t, encoded)
	if len(expanded) != len(list) {
		t.Fatalf("expanded %d packages, want %d", len(expanded), len(list))
	}
	for i, pkg := range list {
		var want map[string]any
		if err := json.Unmarshal(dumpPackage(pkg), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(expanded[i], want) {
			t.Errorf("package %d expanded to %v, want %v", i, expanded[i], want)
		}
	}
}

// expandPool rebuilds the packages as the host does: each group lists its packages' places and versions,
// the first in full and each later one as the keys it sets and the keys it removes.
func expandPool(t *testing.T, encoded json.RawMessage) map[int]map[string]any {
	t.Helper()
	var groups [][2]json.RawMessage
	unmarshal(t, encoded, &groups)
	expanded := map[int]map[string]any{}
	for _, group := range groups {
		var at []int
		var versions []json.RawMessage
		unmarshal(t, group[0], &at)
		unmarshal(t, group[1], &versions)
		var data map[string]any
		for i, version := range versions {
			if i == 0 {
				unmarshal(t, version, &data)
			} else {
				var change [2]json.RawMessage
				var set map[string]any
				var unset []string
				unmarshal(t, version, &change)
				unmarshal(t, change[0], &set)
				unmarshal(t, change[1], &unset)
				data = maps.Clone(data)
				maps.Copy(data, set)
				for _, key := range unset {
					delete(data, key)
				}
			}
			expanded[at[i]] = data
		}
	}
	return expanded
}

func unmarshal(t *testing.T, data json.RawMessage, target any) {
	t.Helper()
	if err := json.Unmarshal(data, target); err != nil {
		t.Fatalf("decoding %s: %v", data, err)
	}
}

func loadPackage(t *testing.T, data string) packages.Interface {
	t.Helper()
	decoded, err := phpjson.Decode([]byte(data), false)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := packages.Loader{}.Load(decoded.(*phpjson.Array), packages.KindComplete)
	if err != nil {
		t.Fatal(err)
	}
	return pkg
}
