package packages

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
)

// validationMutations replace one top-level key of a valid package with a value Composer checks.
var validationMutations = map[string][]string{
	"name":              {`null`, `5`, `""`, `"Acme/Lib"`, `"acme"`, `"con/x"`, `"acme/x.json"`, `"acme/ok"`},
	"version":           {`[1]`, `1.5`, `"x.y"`, `"dev-main"`, `"1.0.0-RC1"`, `true`},
	"type":              {`"library"`, `"bad type"`, `5`, `"  "`, `"php-ext"`},
	"target-dir":        {`[]`, `"x/y"`},
	"extra":             {`"s"`, `{}`, `{"branch-alias":"x"}`, `{"branch-alias":{"dev-main":"1.0.x-dev","dev-b":5,"dev-c":"1.0","dev-d":"x-dev","1.x":"2.0.x-dev","1.2.x-dev":"1.2.x-dev"}}`},
	"bin":               {`"bin/x"`, `"../x"`, `"a;b"`, `["ok","../x",5,true,"$x"]`, `[]`, `5`},
	"scripts":           {`"x"`, `{"a":"b"}`},
	"description":       {`5`, `"  "`, `"desc"`},
	"homepage":          {`"https://x.org"`, `"ftp://x.org"`, `"x.org"`, `""`, `5`},
	"keywords":          {`["ok","b@d","with space","é1"]`, `[true]`, `"x"`, `[1.5]`},
	"license":           {`"MIT"`, `["MIT",5,null]`, `5`, `{"a":"MIT","b":[1]}`},
	"authors":           {`[{"name":"A","email":"bad","homepage":"ftp://x"},{"name":5},"x",{"email":"a@b.co","homepage":"https://h.io"},{"homepage":"x"}]`, `"x"`, `[]`, `[{"email":5}]`},
	"support":           {`{"email":"no","irc":"http://x","issues":"https://i.io","wiki":"w","rss":5,"chat":"irc://x/y"}`, `{"irc":"ircs://x/y"}`, `{"email":"a@b.io"}`, `5`},
	"funding":           {`[{"type":"x","url":"ftp://x"},5,{"url":5},{"url":"https://f.io","type":1}]`, `[]`},
	"php-ext":           {`{"extension-name":5,"priority":"1","support-zts":1,"build-path":5,"download-url-method":["x",5],"os-families":["linux","mars",4],"configure-options":[5,{},{"name":5},{"name":"a","needs-value":1,"description":2}]}`, `{"os-families":["x"],"os-families-exclude":["y"]}`, `{"download-url-method":[]}`, `{"download-url-method":"pre-packaged-source","os-families":[]}`, `{"priority":5}`},
	"require":           {`{"acme/ok":"^1.0","Acme/Up":"^1","php":">=7","bad name!":"1","acme/x":5,"acme/y":"nope","acme/z":"*","acme/w":"1.0.0","acme/n":">2 <1","acme/lib":"1"}`, `"x"`},
	"conflict":          {`{"acme/r":"1.0","acme/c":"2.0"}`},
	"replace":           {`{"acme/r":"self.version"}`},
	"provide":           {`{"acme/p":"self.version","acme/q":"1.0"}`},
	"require-dev":       {`{"acme/d":"^2"}`},
	"suggest":           {`{"acme/s":"why","acme/t":5}`},
	"minimum-stability": {`"RC"`, `"rc"`, `"stable"`, `"foo"`, `5`},
	"autoload":          {`{"psr-4":{"A\\":"src","B":"x","":"y"},"classmap":["x"],"bad":[]}`, `{"psr-0":{"A":"x"}}`, `{"psr-4":{"A\\":"x"}}`},
	"source":            {`{"type":"git","url":"https://x/y.git","reference":"abc"}`, `{"type":5,"url":["x"]}`, `{"type":"git","url":"-x","reference":" -r"}`, `{"type":"perforce","url":"rsh:cmd","reference":"1"}`, `{"type":"perforce","url":"ssl:host:1666","reference":"1"}`, `{"url":"x","reference":1.5}`},
	"dist":              {`{"type":"zip","url":"https://x/y.zip"}`, `{}`, `{"type":"zip"}`, `{"type":"zip","url":"u","reference":12}`},
	"include-path":      {`["a",5,false]`},
	"transport-options": {`"x"`, `{"ssl":{}}`},
	"config":            {`{"platform":{"php":"8.1","ext-x":false,"ext-y":5,"lib-z":"bad version!","ext-a":[1]}}`, `{"platform":"7.4"}`, `"x"`},
}

const validatingScript = `
use Composer\Package\Loader\ArrayLoader;
use Composer\Package\Loader\ValidatingArrayLoader;
use Composer\Package\Loader\InvalidPackageException;
use Composer\Package\Dumper\ArrayDumper;
$dumper = new ArrayDumper();
$out = [];
foreach ($input['configs'] as $json) {
	$loader = new ValidatingArrayLoader(new ArrayLoader(null, true), true, null, $input['flags']);
	try {
		$package = $loader->load(json_decode($json, true));
		$out[] = ['warnings' => $loader->getWarnings(), 'dump' => json_encode($dumper->dump($package), JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE)];
	} catch (InvalidPackageException $e) {
		$out[] = ['errors' => $e->getErrors(), 'warnings' => $e->getWarnings(), 'message' => $e->getMessage()];
	} catch (\TypeError $e) {
		$out[] = ['crash' => $e->getMessage()];
	}
}
echo json_encode($out);
`

type validationResult struct {
	Errors   []string `json:"errors"`
	Warnings []string `json:"warnings"`
	Dump     string   `json:"dump"`
	Message  string   `json:"message"`
	// Crash is a PHP TypeError: Composer cannot load the data at all, so Pico's result is not compared.
	Crash string `json:"crash,omitempty"`
}

func validationConfigs() []string {
	base := map[string]string{"name": `"acme/lib"`, "version": `"1.0.0"`, "time": `"2024-01-01 00:00:00"`}
	render := func(fields map[string]string, order []string) string {
		var parts []string
		for _, key := range order {
			parts = append(parts, `"`+key+`":`+fields[key])
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
	var keys []string
	for key := range validationMutations {
		keys = append(keys, key)
	}
	slicesSort(keys)
	var configs []string
	for _, key := range keys {
		for _, value := range validationMutations[key] {
			fields := map[string]string{"name": base["name"], "version": base["version"], "time": base["time"], key: value}
			configs = append(configs, render(fields, uniqueOrder("name", "version", "time", key)))
		}
	}
	rng := rand.New(rand.NewPCG(11, 4)) // #nosec G404 -- seeded, repeatable test data.
	for range 400 {
		fields := map[string]string{"name": base["name"], "version": base["version"]}
		order := []string{"name", "version"}
		for range 1 + rng.IntN(4) {
			key := keys[rng.IntN(len(keys))]
			values := validationMutations[key]
			if _, seen := fields[key]; !seen {
				order = append(order, key)
			}
			fields[key] = values[rng.IntN(len(values))]
		}
		configs = append(configs, render(fields, order))
	}
	return configs
}

func uniqueOrder(keys ...string) []string {
	var out []string
	seen := map[string]bool{}
	for _, k := range keys {
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

func slicesSort(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// spdxWarning reports the license warnings Pico does not produce, as it does not ship the SPDX list.
func spdxWarning(w string) bool {
	return strings.HasPrefix(w, "License ") && (strings.Contains(w, "SPDX") || strings.Contains(w, "extra spaces"))
}

func TestValidatingLoaderMatchesComposer(t *testing.T) {
	configs := validationConfigs()
	crashes := 0
	defer func() { t.Logf("%d of %d PHP runs crashed", crashes, 2*len(configs)) }()
	for _, flags := range []ValidationFlags{0, CheckAll} {
		var want []validationResult
		testphp.Composer(t, validatingScript, map[string]any{"configs": configs, "flags": int(flags)}, &want)
		loader := ValidatingLoader{Loader: Loader{LoadOptions: true}, Flags: flags}
		for i, config := range configs {
			data, err := phpjson.DecodeString(config, true)
			if err != nil {
				t.Fatal(err)
			}
			pkg, warnings, err := loader.Load(data.(*phpjson.Array), KindComplete)
			var got validationResult
			got.Warnings = warnings
			if invalid := (*InvalidPackageError)(nil); err != nil {
				if !asInvalid(err, &invalid) {
					t.Errorf("%s: unexpected error %v", config, err)
					continue
				}
				got.Errors, got.Message = invalid.Errors, invalid.Error()
			} else {
				got.Dump = phpjson.MustEncode(Dump(pkg), phpjson.UnescapedSlashes|phpjson.UnescapedUnicode)
			}
			w := want[i]
			if w.Crash != "" {
				crashes++
				continue
			}
			var kept []string
			for _, warning := range w.Warnings {
				if !spdxWarning(warning) {
					kept = append(kept, warning)
				}
			}
			w.Warnings = kept
			if w.Message != "" {
				w.Message = "Invalid package information: \n" + strings.Join(append(append([]string{}, w.Errors...), kept...), "\n")
			}
			g, _ := json.Marshal(normalize(got))
			e, _ := json.Marshal(normalize(w))
			if string(g) != string(e) {
				t.Errorf("flags %d %s:\n pico     %s\n composer %s", flags, config, g, e)
			}
		}
	}
}

func normalize(r validationResult) validationResult {
	if len(r.Warnings) == 0 {
		r.Warnings = nil
	}
	if len(r.Errors) == 0 {
		r.Errors = nil
	}
	return r
}

func asInvalid(err error, target **InvalidPackageError) bool {
	return errors.As(err, target)
}
