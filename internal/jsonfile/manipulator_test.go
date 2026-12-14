package jsonfile

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
)

type manipulation struct {
	Method string            `json:"method"`
	Args   []json.RawMessage `json:"args"`
}

type manipulationCase struct {
	Contents string         `json:"contents"`
	Ops      []manipulation `json:"ops"`
}

func op(method string, args ...any) manipulation {
	raw := make([]json.RawMessage, len(args))
	for i, a := range args {
		if s, ok := a.(json.RawMessage); ok {
			raw[i] = s
			continue
		}
		encoded, _ := json.Marshal(a)
		raw[i] = encoded
	}
	return manipulation{Method: method, Args: raw}
}

// js passes a JSON value that both sides decode with arrays for objects, as Composer's callers build them.
func js(s string) json.RawMessage { return json.RawMessage(s) }

const pretty = `{
    "name": "acme/app",
    "require": {
        "php": ">=8.1",
        "monolog/monolog": "^3.0"
    },
    "require-dev": {
        "phpunit/phpunit": "^11.0"
    },
    "config": {
        "sort-packages": true,
        "platform": {
            "php": "8.1.0"
        },
        "allow-plugins": {
            "a/b": true
        }
    },
    "extra": {
        "branch-alias": {
            "dev-main": "1.0-dev"
        }
    },
    "repositories": [
        {
            "type": "vcs",
            "url": "https://github.com/a/b"
        },
        {
            "name": "named",
            "type": "composer",
            "url": "https://repo.example"
        },
        {
            "packagist.org": false
        }
    ]
}`

const twoSpace = "{\n  \"require\": {\n    \"a/b\": \"1.0\"\n  },\n  \"repositories\": {\n    \"foo\": {\n      \"type\": \"vcs\",\n      \"url\": \"https://x\"\n    },\n    \"packagist.org\": false,\n    \"0\": {\"type\": \"path\", \"url\": \"../p\"}\n  }\n}"

const tabs = "{\n\t\"config\": {\n\t\t\"process-timeout\": 300\n\t},\n\t\"scripts\": {\n\t\t\"test\": \"phpunit\",\n\t\t\"build\": [\"a\", \"b\"]\n\t}\n}"

const compact = `{"require":{"a\/b":"1.0","C/D":"2.0"},"config":{},"extra":[],"suggest":{"x/y":"why"}}`

const crlf = "{\r\n    \"name\": \"a/b\",\r\n    \"config\": {\r\n        \"vendor-dir\": \"lib\"\r\n    }\r\n}"

var manipulationCases = []manipulationCase{
	{Contents: pretty, Ops: []manipulation{
		op("addLink", "require", "psr/log", "^3.0", false),
		op("addLink", "require", "Monolog/Monolog", "^3.5", false),
		op("addLink", "require-dev", "ext-json", "*", true),
		op("addLink", "conflict", "x/y", "<1.0", false),
		op("removeLink", "require-dev", "phpunit/phpunit"),
		op("removeLink", "require-dev", "ext-json"),
		op("removeLink", "require", "missing/pkg"),
	}},
	{Contents: pretty, Ops: []manipulation{
		op("addConfigSetting", "process-timeout", 600),
		op("addConfigSetting", "platform.ext-intl", "1.0"),
		op("addConfigSetting", "allow-plugins.c/d", false),
		op("addConfigSetting", "github-oauth.github.com", "token"),
		op("addConfigSetting", "policy.advisories.block", true),
		op("addConfigSetting", "policy.advisories.ignore", js(`{"CVE-1": "reason"}`)),
		op("removeConfigSetting", "policy.advisories.block"),
		op("removeConfigSetting", "platform.php"),
		op("removeConfigSetting", "sort-packages"),
		op("removeConfigSetting", "allow-plugins.a/b"),
		op("removeConfigSetting", "policy.advisories.ignore"),
		op("removeConfigSetting", "missing"),
	}},
	{Contents: pretty, Ops: []manipulation{
		op("addProperty", "description", "An app"),
		op("addProperty", "extra.foo", js(`{"bar": [1, 2]}`)),
		op("addProperty", "extra.branch-alias.dev-next", "2.0-dev"),
		op("addProperty", "scripts.test", js(`["phpunit", "@lint"]`)),
		op("addProperty", "suggest.ext-zip", "For zips"),
		op("addProperty", "name", "acme/renamed"),
		op("removeProperty", "extra.branch-alias.dev-main"),
		op("removeProperty", "extra.branch-alias"),
		op("removeProperty", "name"),
		op("removeProperty", "repositories"),
		op("removeProperty", "autoload.psr-4"),
	}},
	{Contents: pretty, Ops: []manipulation{
		op("addRepository", "local", js(`{"type": "path", "url": "../local"}`), true),
		op("addRepository", "first", js(`{"type": "vcs", "url": "https://first"}`), false),
		op("addRepository", "packagist.org", false, true),
		op("setRepositoryUrl", "named", "https://changed"),
		op("setRepositoryUrl", "missing", "https://x"),
		op("insertRepository", "mid", js(`{"type": "artifact", "url": "dist"}`), "named", 1),
		op("removeRepository", "named"),
		op("removeRepository", "packagist.org"),
		op("removeRepository", "local"),
	}},
	{Contents: twoSpace, Ops: []manipulation{
		op("addLink", "require", "c/d", "^1.0", false),
		op("addRepository", "bar", js(`{"type": "vcs", "url": "https://bar"}`), true),
		op("setRepositoryUrl", "foo", "https://y"),
		op("removeRepository", "foo"),
		op("addConfigSetting", "vendor-dir", "lib"),
	}},
	{Contents: twoSpace, Ops: []manipulation{
		op("removeRepository", "packagist.org"),
		op("removeRepository", "foo"),
		op("insertRepository", "", js(`{"type": "pear", "url": "https://pear"}`), "0", 0),
	}},
	{Contents: tabs, Ops: []manipulation{
		op("addConfigSetting", "process-timeout", 0),
		op("addConfigSetting", "cache-dir", "/tmp/cache"),
		op("addProperty", "scripts.post-install-cmd", "echo done"),
		op("addProperty", "scripts.build.0", "c"),
		op("removeProperty", "scripts.build"),
		op("addListItem", "keywords", "go", true),
		op("addListItem", "keywords", "php", false),
		op("insertListItem", "keywords", "mid", 1),
		op("removeListItem", "keywords", 0),
		op("removeListItem", "keywords", 1),
	}},
	{Contents: compact, Ops: []manipulation{
		op("addLink", "require", "a/b", "^2.0", true),
		op("addLink", "require", "c/d", "3.0", false),
		op("addConfigSetting", "bin-dir", "bin"),
		op("addProperty", "extra.foo", "bar"),
		op("addMainKey", "license", "MIT"),
		op("removeSubNode", "suggest", "x/y"),
		op("removeMainKeyIfEmpty", "suggest"),
		op("addRepository", "", js(`{"type": "path", "url": "a"}`), true),
		op("addRepository", "", js(`{"type": "path", "url": "b"}`), false),
		op("removeListItem", "repositories", 1),
	}},
	{Contents: crlf, Ops: []manipulation{
		op("addConfigSetting", "bin-dir", "bin"),
		op("addLink", "require", "a/b", "^1", false),
		op("removeConfigSetting", "vendor-dir"),
		op("removeMainKey", "name"),
	}},
	// Like JsonManipulator::addLink, a constraint replacing an existing one goes in unescaped; callers pass
	// parsed constraints only. Found by FuzzManipulatorLinks.
	{Contents: `{"require":{"a/b":"1"}}`, Ops: []manipulation{
		op("addLink", "require", "a/b", `x"y`, false),
	}},
	{Contents: `{"require":{"x":{}}}`, Ops: []manipulation{
		op("removeLink", "require", "X"),
	}},
	{Contents: `{"require":{"x":"1","y":{}}}`, Ops: []manipulation{
		op("removeLink", "require", "X"),
		op("removeLink", "require", "y"),
	}},
	{Contents: `{"require":{"a/b":"1","a/b":"2"}}`, Ops: []manipulation{
		op("removeLink", "require", "a/b"),
	}},
	// JsonManipulator's pattern is extended, so the space in a name is ignored and " " finds "".
	{Contents: `{"require":{"":""}}`, Ops: []manipulation{
		op("addLink", "require", " ", "0", false),
	}},
	{Contents: "", Ops: []manipulation{
		op("addConfigSetting", "vendor-dir", "lib"),
		op("addLink", "require", "a/b", "^1", true),
	}},
	{Contents: "{}", Ops: []manipulation{
		op("addSubNode", "http-basic", "example.org", js(`{"username": "u", "password": "p"}`), true),
		op("addSubNode", "http-basic", "other.org", js(`{"username": "x", "password": "y"}`), true),
		op("removeSubNode", "http-basic", "example.org"),
		op("removeSubNode", "http-basic", "other.org"),
		op("removeMainKeyIfEmpty", "http-basic"),
	}},
	{Contents: "{\n}\n", Ops: []manipulation{
		op("addMainKey", "a", js(`[]`)),
		op("addMainKey", "b", js(`{}`)),
		op("addMainKey", "c", js(`{"x": {"y": []}, "z": [1, {"k": "v"}]}`)),
		op("changeEmptyMainKeyFromAssocToList", "b"),
		op("addListItem", "a", js(`{"k": 1}`), true),
		op("removeMainKey", "c"),
		op("removeMainKey", "b"),
		op("removeMainKey", "a"),
	}},
	{Contents: `{"a": 1, "a b": 2, "c/d": {"e": "f"}, "x": {"k\/l": 1, "k/l": 2}}`, Ops: []manipulation{
		op("addMainKey", "a b", 3),
		op("removeMainKey", "a"),
		op("addSubNode", "x", "k/l", 5, true),
		op("removeSubNode", "x", "k/l"),
		op("addSubNode", "c/d", "g", "h", false),
	}},
	{Contents: `{"config": "oops", "extra": {"list": [1, 2, 3]}}`, Ops: []manipulation{
		op("addConfigSetting", "vendor-dir", "lib"),
		op("addProperty", "extra.list.1", "two"),
		op("removeProperty", "extra.list.0"),
	}},
	{Contents: `["not", "object"]`, Ops: []manipulation{}},
	{Contents: "{\n    \"require\": {\"a/b\": \"1\",}\n}", Ops: []manipulation{
		op("addLink", "require", "c/d", "2", false),
	}},
}

func runManipulation(t *testing.T, c manipulationCase) []string {
	m, err := NewManipulator(c.Contents)
	if err != nil {
		return []string{"error: " + err.Error()}
	}
	var out []string
	for _, o := range c.Ops {
		args := make([]any, len(o.Args))
		for i, raw := range o.Args {
			v, err := phpjson.Decode(raw, true)
			if err != nil {
				t.Fatalf("arg %s: %v", raw, err)
			}
			args[i] = v
		}
		ok, err := callManipulation(m, o.Method, args)
		if err != nil {
			out = append(out, "error: "+err.Error())
			continue
		}
		out = append(out, fmt.Sprintf("%v", ok), m.Contents())
	}
	return out
}

func str(v any) string { return v.(string) }

func num(v any) int { return int(v.(int64)) }

func callManipulation(m *Manipulator, method string, a []any) (bool, error) {
	switch method {
	case "addLink":
		return m.AddLink(str(a[0]), str(a[1]), str(a[2]), a[3].(bool))
	case "removeLink":
		return m.RemoveLink(str(a[0]), str(a[1]))
	case "addConfigSetting":
		return m.AddConfigSetting(str(a[0]), a[1])
	case "removeConfigSetting":
		return m.RemoveConfigSetting(str(a[0]))
	case "addProperty":
		return m.AddProperty(str(a[0]), a[1])
	case "removeProperty":
		return m.RemoveProperty(str(a[0]))
	case "addRepository":
		return m.AddRepository(str(a[0]), a[1], a[2].(bool))
	case "insertRepository":
		return m.InsertRepository(str(a[0]), a[1], str(a[2]), num(a[3]))
	case "setRepositoryUrl":
		return m.SetRepositoryURL(str(a[0]), str(a[1]))
	case "removeRepository":
		return m.RemoveRepository(str(a[0]))
	case "addSubNode":
		return m.AddSubNode(str(a[0]), str(a[1]), a[2], a[3].(bool))
	case "removeSubNode":
		return m.RemoveSubNode(str(a[0]), str(a[1]))
	case "addListItem":
		return m.AddListItem(str(a[0]), a[1], a[2].(bool))
	case "insertListItem":
		return m.InsertListItem(str(a[0]), a[1], num(a[2]))
	case "removeListItem":
		return m.RemoveListItem(str(a[0]), num(a[1]))
	case "addMainKey":
		return m.AddMainKey(str(a[0]), a[1])
	case "removeMainKey":
		return m.RemoveMainKey(str(a[0]))
	case "removeMainKeyIfEmpty":
		return m.RemoveMainKeyIfEmpty(str(a[0]))
	case "changeEmptyMainKeyFromAssocToList":
		return m.ChangeEmptyMainKeyFromAssocToList(str(a[0]))
	}
	panic("unknown method " + method)
}

func TestManipulatorMatchesComposer(t *testing.T) {
	var want [][]string
	testphp.Composer(t, `$out = [];
		foreach ($input as $case) {
			$row = [];
			try {
				$m = new Composer\Json\JsonManipulator($case['contents']);
			} catch (\Throwable $e) {
				$out[] = ['error: '.$e->getMessage()];
				continue;
			}
			foreach ($case['ops'] as $op) {
				$args = array_map(fn ($a) => json_decode($a, true), $op['args']);
				try {
					$ok = $m->{$op['method']}(...$args);
					$row[] = $ok ? 'true' : 'false';
					$row[] = $m->getContents();
				} catch (\Throwable $e) {
					$row[] = 'error: '.$e->getMessage();
				}
			}
			$out[] = $row;
		}
		echo json_encode($out);`, encodeCases(t), &want)
	for i, c := range manipulationCases {
		got := runManipulation(t, c)
		for j := range max(len(got), len(want[i])) {
			var g, w string
			if j < len(got) {
				g = got[j]
			}
			if j < len(want[i]) {
				w = want[i][j]
			}
			if g != w {
				t.Errorf("case %d step %d (%v):\n got  %q\n want %q", i, j/2, opName(c, j/2), g, w)
				break
			}
		}
	}
}

func opName(c manipulationCase, i int) string {
	if i < len(c.Ops) {
		return c.Ops[i].Method
	}
	return "?"
}

// encodeCases sends each argument as JSON text, so PHP decodes it with arrays as Go does.
func encodeCases(t *testing.T) []map[string]any {
	var out []map[string]any
	for _, c := range manipulationCases {
		ops := []map[string]any{}
		for _, o := range c.Ops {
			args := make([]string, len(o.Args))
			for i, a := range o.Args {
				args[i] = string(a)
			}
			ops = append(ops, map[string]any{"method": o.Method, "args": args})
		}
		out = append(out, map[string]any{"contents": c.Contents, "ops": ops})
	}
	return out
}

// A value that is not UTF-8 fails as JsonFile::encode does, rather than panicking (found by FuzzManipulatorLinks).
func TestApplyReportsValuesThatDoNotEncode(t *testing.T) {
	m, err := NewManipulator(pretty)
	if err != nil {
		t.Fatal(err)
	}
	changed, err := m.Apply(func(m *Manipulator) (bool, error) { return m.AddProperty("extra.foo", "\xd0") })
	want := "JSON encoding failed: Malformed UTF-8 characters, possibly incorrectly encoded"
	if changed || err == nil || err.Error() != want {
		t.Errorf("got %v, %v; want %q", changed, err, want)
	}
}
