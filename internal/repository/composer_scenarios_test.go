package repository

import (
	"crypto/sha1" // #nosec G505 -- Composer's include hashes are SHA-1.
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

const lastModified = "Mon, 01 Jan 2024 00:00:00 GMT"

func hashOf(body string, sum func([]byte) []byte) string {
	return hex.EncodeToString(sum([]byte(body)))
}

func sha1Of(b []byte) []byte   { s := sha1.Sum(b); return s[:] } // #nosec G401 -- matches Composer's include hashes.
func sha256Of(b []byte) []byte { s := sha256.Sum256(b); return s[:] }

func TestComposerRepositoryV2MatchesComposer(t *testing.T) {
	server := newMetadataServer(t, map[string]route{
		"/packages.json": {lastModified: lastModified, body: `{"packages":[],"metadata-url":"/p2/%package%.json","notify-batch":"/downloads/",
			"search":"/search.json?q=%query%&type=%type%","list":"/packages/list.json","providers-api":"/providers/%package%.json",
			"mirrors":[{"dist-url":"/dists/%package%/%version%/r%reference%.%type%","preferred":true},{"git-url":"https://mirror.example/%package%.git"}]}`},
		"/p2/acme/lib.json": {lastModified: lastModified, body: `{"minified":"composer/2.0","packages":{"acme/lib":[
			{"name":"acme/lib","version":"2.0.0-beta1","version_normalized":"2.0.0.0-beta1","dist":{"type":"zip","url":"{{url}}/dist/lib.zip","reference":"abc"},"require":{"php":">=7"}},
			{"version":"1.1.0","version_normalized":"1.1.0.0","require":"__unset","description":"Set by 1.1.0"},
			{"version":"1.0.0","version_normalized":"1.0.0.0","dist":{"type":"zip","url":"https://elsewhere.example/lib.zip","reference":"def"}}]}}`},
		"/p2/acme/lib~dev.json": {lastModified: lastModified, body: `{"packages":{"acme/lib":[{"name":"acme/lib","version":"dev-main","version_normalized":"dev-main",
			"extra":{"branch-alias":{"dev-main":"2.x-dev"}},"default-branch":true,"source":{"type":"git","url":"https://example.org/lib.git","reference":"abc"}}]}}`},
		"/p2/acme/flaky.json":                                {lastModified: lastModified, failConditional: true, body: `{"packages":{"acme/flaky":[{"name":"acme/flaky","version":"1.0.0"}]}}`},
		"/p2/acme/other.json":                                {body: `{"packages":{"acme/else":[{"name":"acme/else","version":"1.0.0"}]}}`},
		"/p2/acme/broken.json":                               {body: `{"packages":`},
		"/search.json?q=lib+x&type=":                         {body: `{"results":[{"name":"acme/lib","description":"Lib","downloads":3},{"name":"virt/lib","virtual":true}]}`},
		"/packages/list.json?filter=acme%2F%2A":              {body: `{"packageNames":["acme/lib","acme/flaky"]}`},
		"/packages/list.json":                                {body: `{"packageNames":["acme/lib","acme/flaky","other/x"]}`},
		"/providers/psr/log.json":                            {body: `{"providers":[{"name":"acme/log","description":"Logs","type":"library"}]}`},
		"/packages/list.json?vendor=acme&filter=acme%2Fl%2A": {body: `{"packageNames":["acme/lib"]}`},
	})
	all := []string{"stable", "beta", "dev"}
	runs := [][]call{
		{
			{Op: "load", Order: []string{"acme/lib", "acme/missing", "acme/other", "php"}, Acceptable: all},
			{Op: "load", Order: []string{"acme/flaky"}, Acceptable: []string{"stable"}},
			{Op: "find", Name: "ACME/Lib", Constraint: str("^1.0")},
			{Op: "names", Name: "acme/*"},
			{Op: "names"},
			{Op: "search", Query: "lib x"},
			{Op: "search", Query: "^acme/l", Mode: 1},
			{Op: "search", Query: "oth", Mode: 2},
			{Op: "providers", Name: "psr/log"},
			{Op: "providers", Name: "psr/none"},
			{Op: "load", Order: []string{"acme/broken"}, Acceptable: []string{"stable"}},
		},
		{
			{Op: "load", Names: map[string]string{"acme/lib": "^2.0@dev"}, Order: []string{"acme/lib"}, Acceptable: []string{"dev"}},
			{Op: "load", Order: []string{"acme/lib"}, Acceptable: []string{"stable"}, Flags: map[string]int{"acme/lib": 20}},
			{Op: "load", Order: []string{"acme/flaky"}, Acceptable: []string{"stable"}},
		},
		{
			// 1.1.0 is rejected, yet 1.0.0 still expands from it; 2.0.0-beta1 keeps what it had.
			{Op: "load", Names: map[string]string{"acme/lib": "2.0.0-beta1 || 1.0.0"}, Order: []string{"acme/lib"}, Acceptable: all},
		},
	}
	compareComposerRepo(t, server, "", runs)
}

func TestComposerRepositoryV1MatchesComposer(t *testing.T) {
	include := `{"packages":{"acme/b":{"1.0.0":{"name":"acme/b","version":"1.0.0","provide":{"virt/b":"1.0"},"description":"Bee"}}}}`
	server := newMetadataServer(t, map[string]route{
		"/repo/packages.json": {body: `{"packages":{"acme/a":{"1.0.0":{"name":"acme/a","version":"1.0.0","keywords":["alpha"],"dist":{"type":"zip","url":"{{url}}/repo/a.zip"}},
			"dev-main":{"name":"Acme/A","version":"dev-main","extra":{"branch-alias":{"dev-main":"1.1.x-dev"}}}}},
			"includes":{"include/all$abc.json":{"sha1":"` + hashOf(include, sha1Of) + `"}},"notify":"/notify"}`},
		"/repo/include/all%24abc.json": {body: include},
	})
	runs := [][]call{{
		{Op: "providers", Name: "virt/b"},
		{Op: "load", Order: []string{"acme/a", "acme/b", "acme/c"}, Acceptable: []string{"stable"}},
		{Op: "load", Names: map[string]string{"acme/a": "1.1.*@dev"}, Order: []string{"acme/a"}, Acceptable: []string{"dev"}},
		{Op: "find", Name: "acme/a"},
		{Op: "names", Name: "*b"},
		{Op: "search", Query: "alpha"},
		{Op: "providers", Name: "virt/b"},
	}, {
		{Op: "load", Order: []string{"acme/b"}, Acceptable: []string{"stable"}},
	}}
	compareComposerRepo(t, server, "/repo/", runs)
}

func TestComposerRepositoryProvidersMatchComposer(t *testing.T) {
	provider := `{"packages":{"acme/c":{"1.0.0":{"name":"acme/c","version":"1.0.0","uid":1},"1.0.1":{"name":"acme/c","version":"1.0.1","uid":2},
		"dup":{"name":"acme/c","version":"1.0.2","uid":2},"dev-x":{"name":"acme/c","version":"dev-x","uid":3,"extra":{"branch-alias":{"dev-x":"1.1.x-dev"}}}}}}`
	tampered := `{"packages":{"acme/d":{"1.0.0":{"name":"acme/d","version":"1.0.0"}}}}`
	listing := `{"providers":{"acme/c":{"sha256":"` + hashOf(provider, sha256Of) + `"},"acme/d":{"sha256":"0000"}}}`
	server := newMetadataServer(t, map[string]route{
		"/packages.json": {body: `{"packages":[],"providers-url":"/p/%package%$%hash%.json","provider-includes":{"p/provider-latest$%hash%.json":{"sha256":"` + hashOf(listing, sha256Of) + `"}}}`},
		"/p/provider-latest%24" + hashOf(listing, sha256Of) + ".json": {body: listing},
		"/p/acme/c%24" + hashOf(provider, sha256Of) + ".json":         {body: provider},
		"/p/acme/d%240000.json":                                       {body: tampered},
	})
	runs := [][]call{{
		{Op: "load", Order: []string{"acme/c", "acme/nope"}, Acceptable: []string{"stable", "dev"}},
		{Op: "find", Name: "acme/c", Constraint: str("1.0.1")},
		{Op: "names"},
		{Op: "names", Name: "acme/d"},
		{Op: "load", Order: []string{"acme/d"}, Acceptable: []string{"stable"}},
	}, {
		{Op: "load", Order: []string{"acme/c"}, Acceptable: []string{"stable"}},
	}}
	compareComposerRepo(t, server, "", runs)
}

func TestComposerRepositoryPartialPackagesMatchComposer(t *testing.T) {
	server := newMetadataServer(t, map[string]route{
		"/packages.json": {body: `{"packages":{"acme/p":[{"name":"acme/p","version":"1.0.0","provide":{"virt/x":"1.0"}},{"name":"Acme/P","version":"1.1.0"}],
			"wrong/key":[{"name":"acme/r","version":"0.1.0"}]},
			"metadata-url":"/p2/%package%.json","available-packages":["acme/p","ACME/Q","acme/r"]}`},
		"/p2/acme/q.json": {body: `{"packages":{"acme/q":[{"name":"acme/q","version":"3.0.0"}]}}`},
	})
	runs := [][]call{{
		{Op: "providers", Name: "virt/x"},
		{Op: "load", Order: []string{"acme/p", "acme/q", "acme/unlisted"}, Acceptable: []string{"stable"}},
		{Op: "find", Name: "acme/p", Constraint: str("1.1.0")},
		{Op: "find", Name: "acme/unlisted"},
		{Op: "names"},
		{Op: "search", Query: "acme", Mode: 1},
	}}
	compareComposerRepo(t, server, "", runs)
}

func TestComposerRepositoryAdvisoriesAndFiltersMatchComposer(t *testing.T) {
	server := newMetadataServer(t, map[string]route{
		"/packages.json": {lastModified: lastModified, body: `{"packages":[],"metadata-url":"/p2/%package%.json","available-packages":["acme/a","acme/b","acme/c"],
			"security-advisories":{"metadata":true,"api-url":"/api/security-advisories/"},
			"filter":{"metadata":true,"summary-url":"/filter-summary.json","lists":{"malware":{"enabled":true},"custom":{"enabled":true},"advisories":{"enabled":true},"off":{"enabled":false}}}}`},
		"/p2/acme/a.json": {lastModified: lastModified, body: `{"packages":{"acme/a":[{"name":"acme/a","version":"1.0.0"}]},
			"security-advisories":[{"advisoryId":"PKSA-a1","affectedVersions":">=1.0,<1.1"},{"advisoryId":"PKSA-a2","affectedVersions":">=2.0"}],
			"filter":{"malware":[{"constraint":"1.0.0","reason":"bad","url":"https://example.org/a"},{"constraint":"^2.0","reason":"later"}],"custom":[{"package":"acme/a","constraint":"*","id":"C-1","source":"S"}]}}`},
		"/p2/acme/b.json": {lastModified: lastModified, body: `{"packages":{"acme/b":[{"name":"acme/b","version":"1.5.0"}]}}`},
		"/api/security-advisories/": {body: `{"advisories":{"acme/b":[{"advisoryId":"PKSA-b1","packageName":"acme/b","affectedVersions":"<2","title":"T",
			"sources":[{"name":"GitHub","remoteId":"GHSA-x"}],"reportedAt":"2024-01-01 00:00:00","cve":"CVE-1","link":"https://l","severity":"high"}],"other/x":[]}}`},
		"/filter-summary.json": {lastModified: lastModified, body: `{"filter":{"malware":{"acme/a":"1.0.0","acme/b":"9.9"}}}`},
	})
	names := map[string]string{"acme/a": "1.0.0", "acme/b": "1.5.0", "acme/zzz": "*"}
	order := []string{"acme/a", "acme/b", "acme/c", "acme/zzz"}
	runs := [][]call{
		{
			{Op: "has"},
			{Op: "advisories", Names: names, Order: order, Partial: true},
			{Op: "advisories", Names: names, Order: order},
			{Op: "filter", Names: names, Order: order, Lists: []string{"malware", "custom"}},
		},
		{
			{Op: "filter", Names: names, Order: order, Lists: []string{"malware"}},
		},
	}
	compareComposerRepo(t, server, "", runs)
}
