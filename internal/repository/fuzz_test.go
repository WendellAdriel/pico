package repository

import (
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// Minified v2 metadata comes from remote repositories, so expanding and loading it must not panic.
func FuzzExpandMetadata(f *testing.F) {
	f.Add(`[{"name":"a/b","version":"1.0.0","require":{"php":">=8.1"}},{"version":"1.1.0","require":"__unset"},{"version":"2.0.0"}]`)
	f.Add(`[{"name":"a/b","version":"dev-main","source":{"type":"git","url":"x","reference":"abc"},"extra":{"branch-alias":{"dev-main":"1.x-dev"}}}]`)
	f.Add(`[{"version":"1"},null,[],{"name":"__unset"}]`)
	f.Add(`{"0":{"name":"a/b","version":"1.0"}}`)
	f.Fuzz(func(_ *testing.T, data string) {
		versions, _ := phpjson.DecodeString(data, true)
		list, ok := versions.(*phpjson.Array)
		if !ok {
			return
		}
		_, _ = packages.Loader{}.LoadPackages(expandMetadata(list))
	})
}
