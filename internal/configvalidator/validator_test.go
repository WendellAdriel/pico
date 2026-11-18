package configvalidator

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/testphp"
)

var manifests = []string{
	`{"name":"acme/lib","description":"d","license":"MIT"}`,
	`{}`,
	`[]`,
	`{"name":"Acme/MyLib","description":"d","license":"MIT"}`,
	`{"name":"acme/lib","version":"1.0.0","license":"GPL-2.0+"}`,
	`{"name":"acme/lib","license":["GPL-3.0","LGPL-2.1","AGPL-1.0","proprietary","Nope"]}`,
	`{"name":"acme/lib","license":"eCos-2.0"}`,
	`{"name":"acme/lib","license":""}`,
	`{"name":"acme/lib","license":"MIT","type":"composer-installer"}`,
	`{"name":"acme/lib","license":"MIT","require":{"a/b":"^1","c/d":"^2","e/f":"dev-main#abc"},"require-dev":{"a/b":"^1","c/d":"^3","g/h":"1.0#x"}}`,
	`{"name":"acme/lib","license":"MIT","require":{"a/b":"^1"},"require-dev":{"c/d":"^1"},"provide":{"a/b":"1.0"},"replace":{"c/d":"1.0","x/y":"1"}}`,
	`{"name":"acme/lib","license":"MIT","scripts":{"test":"phpunit"},"scripts-descriptions":{"test":"t","lint":"l"},"scripts-aliases":{"build":["b"]}}`,
	`{"name":"acme/lib","license":"MIT","autoload":{"psr-0":{"":"src"},"psr-4":{"":"src","A\\":"a"}}}`,
	`{"name":"acme/lib","license":"MIT","name":"acme/other"}`,
	`{"name":"acme/lib","license":"MIT","require":{"a/b":"^1"},"require":{"a/b":"^2"}}`,
	`{"name":"acme/lib","license":"MIT","unknown":true}`,
	`{"name":"acme/lib","license":"MIT","require":"x"}`,
	`{"name":"acme/lib","license":"MIT","require":{"acme/x":"nope","acme/y":"*"}}`,
	`{"name":"acme/lib","license":"MIT","time":"2099-01-01","version":"x.y"}`,
	`{"name":"bad name","license":"MIT"}`,
	`{"license":"MIT","minimum-stability":"foo"}`,
	`{"name":"acme/lib",`,
	`"just a string"`,
}

// Validate reports what ConfigValidator::validate reports, with and without the optional checks.
func TestValidateMatchesComposer(t *testing.T) {
	dir := t.TempDir()
	var files []string
	for i, manifest := range manifests {
		file := filepath.Join(dir, strconv.Itoa(i), "composer.json")
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, file)
	}
	crashes := 0
	defer func() { t.Logf("%d of %d PHP runs crashed", crashes, 2*len(files)) }()
	for _, mode := range []struct {
		flags        packages.ValidationFlags
		checkVersion bool
	}{{packages.CheckAll, true}, {0, false}} {
		var want []json.RawMessage
		testphp.Composer(t, `
			$validator = new Composer\Util\ConfigValidator(new Composer\IO\NullIO());
			$out = [];
			foreach ($input['files'] as $file) {
				try {
					$out[] = $validator->validate($file, $input['flags'], $input['version'] ? Composer\Util\ConfigValidator::CHECK_VERSION : 0);
				} catch (\TypeError $e) {
					$out[] = null;
				}
			}
			echo json_encode($out);
		`, map[string]any{"files": files, "flags": int(mode.flags), "version": mode.checkVersion}, &want)
		for i, file := range files {
			if string(want[i]) == "null" {
				crashes++
				continue
			}
			r, err := Validate(file, mode.flags, mode.checkVersion)
			if err != nil {
				t.Errorf("%s: %v", manifests[i], err)
				continue
			}
			got, _ := json.Marshal([]any{nonNil(r.Errors), nonNil(r.PublishErrors), nonNil(r.Warnings)})
			var expected any
			_ = json.Unmarshal(want[i], &expected)
			wantJSON, _ := json.Marshal(expected)
			if string(got) != string(wantJSON) {
				t.Errorf("flags %d %s:\n pico     %s\n composer %s", mode.flags, manifests[i], got, wantJSON)
			}
		}
	}
}

func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}
