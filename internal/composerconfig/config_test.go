package composerconfig

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
)

// mergeCases are sequences of documents merged into a fresh Config.
var mergeCases = [][]string{
	{
		`{"config": {"allow-plugins": {"a/b": true, "c/d": false}}}`,
		`{"config": {"allow-plugins": {"c/d": true, "e/f": true}}}`,
		`{"config": {"allow-plugins": true}}`,
		`{"config": {"allow-plugins": {"g/h": true}}}`,
	},
	{
		`{"config": {"policy": {"advisories": {"ignore": ["A"], "block": true}, "abandoned": true}}}`,
		`{"config": {"policy": {"advisories": {"ignore": ["B"], "ignore-id": {"x": "y"}}, "abandoned": false, "malware": {"ignore-source": ["s"]}}}}`,
		`{"config": {"policy": {"malware": {"ignore-source": ["t"]}, "ignore-unreachable": ["u"], "advisories": "scalar"}}}`,
		`{"config": {"policy": false}}`,
		`{"config": {"policy": {"advisories": true}}}`,
	},
	{
		`{"config": {"preferred-install": {"a/*": "source", "*": "dist"}}}`,
		`{"config": {"preferred-install": "source"}}`,
		`{"config": {"preferred-install": {"b/*": "dist"}}}`,
	},
	{
		`{"config": {"github-domains": ["a", "github.com"], "gitlab-domains": ["gitlab.com", "b"], "forgejo-domains": ["c"], "audit": {"ignore": {"CVE-1": "r"}}}}`,
		`{"config": {"github-domains": ["a", "d"], "audit": {"ignore": ["CVE-2"], "abandoned": "ignore"}, "http-basic": {"x": {"username": "u"}}}}`,
		`{"config": {"http-basic": {"y": {"username": "v"}}, "bearer": null}}`,
		`{"config": {"bearer": {"z": "t"}}}`,
	},
	{
		`{"repositories": [{"type": "vcs", "url": "a"}, {"type": "vcs", "url": "b"}]}`,
		`{"repositories": {"named": {"type": "path", "url": "c"}, "0": {"type": "vcs", "url": "d"}, "packagist": {"type": "composer", "url": "e"}}}`,
		`{"repositories": [{"named": false}, {"type": "composer", "url": "https://repo.packagist.org"}]}`,
		`{"repositories": {"x": false, "packagist": false}}`,
	},
	{
		`{"config": {"vendor-dir": "{$home}/v", "home": "/h/", "bin-dir": "{$vendor-dir}/{$home}", "cafile": "~/ca", "cache-files-maxsize": " 2 kib ", "cache-ttl": "-5", "process-timeout": 1.5}}`,
		`{"config": {"github-protocols": ["ssh", "git"], "secure-http": "false", "disable-tls": true, "discard-changes": "stash", "bin-compat": true, "lock": "false"}}`,
	},
	{
		`{"config": {"cache-ttl": "99999999999999999999", "cache-files-ttl": "1e30", "process-timeout": 1e30, "cache-files-maxsize": "99999999999999999999G"}}`,
	},
}

func TestMergeMatchesComposer(t *testing.T) {
	for i := range mergeCases {
		mergeCases[i] = append([]string{`{"config": {"home": "/u"}}`}, mergeCases[i]...)
	}
	var want []map[string]any
	testphp.Composer(t, `$out = [];
		foreach ($input as $docs) {
			$config = new Composer\Config(false, '/base');
			$error = '';
			try {
				foreach ($docs as $i => $doc) {
					$config->merge(json_decode($doc, true), 'doc'.$i);
				}
			} catch (\Throwable $e) {
				$error = $e->getMessage();
			}
			$sources = (new ReflectionProperty($config, 'sourceOfConfigValue'))->getValue($config);
			$out[] = ['error' => $error, 'raw' => json_encode($config->raw(), JSON_UNESCAPED_SLASHES), 'all' => json_encode($config->all(), JSON_UNESCAPED_SLASHES), 'sources' => json_encode($sources, JSON_UNESCAPED_SLASHES)];
		}
		echo json_encode($out);`, mergeCases, &want)
	for i, docs := range mergeCases {
		config := New(nil, false, "/base")
		mergeError := ""
		for j, doc := range docs {
			data, err := phpjson.DecodeString(doc, true)
			if err != nil {
				t.Fatal(err)
			}
			if err := config.Merge(data, "doc"+string(rune('0'+j))); err != nil {
				mergeError = err.Error()
				break
			}
		}
		all, err := config.All(0)
		if err != nil {
			t.Fatal(err)
		}
		phpSources := map[string]string{}
		_ = json.Unmarshal([]byte(want[i]["sources"].(string)), &phpSources)
		got := map[string]any{"error": mergeError, "raw": encode(t, config.Raw()), "all": encode(t, all)}
		gotSources, _ := json.Marshal(config.sources)
		wantSources, _ := json.Marshal(phpSources)
		got["sources"], want[i]["sources"] = string(gotSources), string(wantSources)
		if sameError(mergeError, want[i]["error"].(string)) {
			got["error"] = want[i]["error"]
		}
		for _, name := range []string{"error", "raw", "all", "sources"} {
			if got[name] != want[i][name] {
				t.Errorf("case %d %s:\n got  %s\n want %s", i, name, got[name], want[i][name])
			}
		}
	}
}

var phpTypeError = regexp.MustCompile(`^\S+\(\): Argument #\d+ .*must be of type array, (\w+) given(?:, called in .*)?$`)

// picoWording turns Composer's messages into Pico's, which name Pico instead of Composer.
var picoWording = strings.NewReplacer("Composer could not find", "Pico could not find", "for composer to run", "for Pico to run")

// sameError reports whether got matches Composer's error want. Where Composer throws a PHP TypeError for a
// value that is not an array, Pico has its own message naming the same type.
func sameError(got, want string) bool {
	m := phpTypeError.FindStringSubmatch(want)
	if m == nil {
		return got == picoWording.Replace(want)
	}
	return got == errMalformedAuth.Error() || strings.HasSuffix(got, " "+m[1]+" given") && !phpTypeError.MatchString(got)
}
