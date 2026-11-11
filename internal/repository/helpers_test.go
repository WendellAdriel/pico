package repository

import (
	"encoding/json"
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

func describeAll(pkgs []packages.Interface) []string {
	out := []string{}
	for _, p := range pkgs {
		out = append(out, describe(p))
	}
	return out
}

func searchJSON(results []SearchResult) []map[string]any {
	out := []map[string]any{}
	for _, r := range results {
		if r.Raw != nil {
			var raw map[string]any
			_ = json.Unmarshal([]byte(phpjson.MustEncode(r.Raw, 0)), &raw)
			out = append(out, raw)
			continue
		}
		row := map[string]any{"name": r.Name, "description": r.Description}
		if r.Abandoned != nil {
			row["abandoned"] = r.Abandoned
		}
		out = append(out, row)
	}
	return out
}

func providersJSON(providers []Provider) []map[string]any {
	out := []map[string]any{}
	for _, p := range providers {
		out = append(out, map[string]any{"name": p.Name, "description": p.Description, "type": p.Type})
	}
	return out
}

// assertJSON compares values through their JSON form, so typed results meet decoded PHP output.
func assertJSON(t *testing.T, what string, i int, got, want any) {
	t.Helper()
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if string(g) == "null" {
		g = []byte("[]")
	}
	if string(w) == "null" {
		w = []byte("[]")
	}
	if string(g) != string(w) {
		t.Errorf("%s #%d = %s, Composer %s", what, i, g, w)
	}
}

func mustDecode(t *testing.T, config string) *phpjson.Array {
	t.Helper()
	decoded, err := phpjson.DecodeString(config, true)
	if err != nil {
		t.Fatal(err)
	}
	return decoded.(*phpjson.Array)
}
