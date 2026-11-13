package lock

import (
	"strings"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

// manifestOnly are composer.json keys that never describe an installed package: pico.lock owns the
// first group, and the second only applies to a root package.
var manifestOnly = []string{
	"name", "version", "version_normalized", "source", "dist", "require", "conflict", "provide", "replace",
	"transport-options", "installation-source", "time", "notification-url",
	"config", "repositories", "minimum-stability", "prefer-stable",
}

// PackageData rebuilds a composer.lock package entry when no current composer.lock exists (decision 9):
// the pico.lock line, with autoload, bin, extra, type and the rest from the package's own composer.json.
// The registry-only fields time, support, funding and notification-url are not recoverable.
func (p Locked) PackageData(manifest *phpjson.Array) (*phpjson.Array, error) {
	data := phpjson.NewArray()
	data.SetString("name", p.Name)
	data.SetString("version", p.Version)
	if manifest != nil {
		for _, key := range manifest.Keys() {
			if !isManifestOnly(key.String()) {
				value, _ := manifest.Get(key)
				data.Set(key, value)
			}
		}
	}
	if p.Source.Type != "" {
		data.SetString("source", originData(p.Source))
	}
	if p.Dist.Type != "" {
		dist := originData(p.Dist)
		if shasum, ok := p.Extras.Get("dist-shasum"); ok {
			dist.SetString("shasum", shasum.Text)
		}
		data.SetString("dist", dist)
	}
	require, err := decoded(objectOrEmpty(p.Require))
	if err != nil {
		return nil, err
	}
	data.SetString("require", require)
	for i, key := range p.Extras.Keys {
		if key == "dist-shasum" {
			continue
		}
		value, err := decoded(p.Extras.Values[i])
		if err != nil {
			return nil, err
		}
		data.SetString(key, value)
	}
	return data, nil
}

func isManifestOnly(key string) bool {
	for _, k := range manifestOnly {
		if k == key {
			return true
		}
	}
	return false
}

func originData(o Origin) *phpjson.Array {
	data := phpjson.NewArray()
	data.SetString("type", o.Type)
	data.SetString("url", o.URL)
	data.SetString("reference", o.Reference)
	return data
}

// decoded turns a parsed value into the arrays the package loader reads.
func decoded(v phpjson.Value) (any, error) {
	var b strings.Builder
	phpjson.WriteCompact(&b, v)
	return phpjson.DecodeString(b.String(), true)
}
