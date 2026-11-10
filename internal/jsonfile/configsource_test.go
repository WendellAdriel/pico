package jsonfile

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
)

type sourceCase struct {
	// Contents is the starting file; empty means the file does not exist.
	Contents string         `json:"contents"`
	Auth     bool           `json:"auth"`
	Ops      []manipulation `json:"ops"`
}

var sourceCases = []sourceCase{
	{Contents: "", Ops: []manipulation{
		op("addConfigSetting", "vendor-dir", "lib"),
		op("addConfigSetting", "github-oauth.github.com", "abc"),
		op("addConfigSetting", "policy.advisories.block", false),
		op("removeConfigSetting", "policy.advisories.block"),
	}},
	{Contents: "", Auth: true, Ops: []manipulation{
		op("addConfigSetting", "http-basic.example.org", js(`{"username": "u", "password": "p"}`)),
		op("addConfigSetting", "bearer.example.org", "tok"),
		op("removeConfigSetting", "http-basic.example.org"),
	}},
	{Contents: pretty, Ops: []manipulation{
		op("addLink", "require", "a/b", "^1.0"),
		op("removeLink", "require-dev", "phpunit/phpunit"),
		op("addRepository", "local", js(`{"type": "path", "url": "../x"}`), true),
		op("insertRepository", "", js(`{"type": "vcs", "url": "https://y"}`), "named", 0),
		op("insertRepository", "", js(`{"type": "vcs", "url": "https://z"}`), "missing", 0),
		op("setRepositoryUrl", "local", "../y"),
		op("removeRepository", "named"),
		op("addProperty", "extra.a.b", "c"),
		op("removeProperty", "extra.a.b"),
		op("addProperty", "name", 5),
	}},
	{Contents: `{"config": [], "extra": {"foo": "scalar"}, "repositories": {"x": {"type": "vcs", "url": "u"}, "y": false}}` + "\n", Ops: []manipulation{
		op("addConfigSetting", "vendor-dir", "lib"),
		op("addProperty", "extra.foo.bar", "baz"),
		op("addRepository", "packagist.org", false, true),
		op("removeRepository", "x"),
	}},
	{Contents: "{\n  \"config\": {\"platform\": []},\n  \"autoload\": {\"psr-4\": []},\n  \"require\": []\n}\n", Ops: []manipulation{
		op("addConfigSetting", "platform.php", "8.2"),
		op("addLink", "require", "a/b", "1"),
		op("removeProperty", "autoload.psr-4"),
		op("addConfigSetting", "policy.advisories.ignore.CVE-1", "why"),
	}},
	{Contents: `{"name": "a/b", "name": "c/d", "config": {"a": 1}, "config": {"b": 2}}`, Ops: []manipulation{
		op("addConfigSetting", "c", 3),
		op("removeConfigSetting", "a"),
	}},
	{Contents: `{"broken": }`, Ops: []manipulation{
		op("addConfigSetting", "vendor-dir", "lib"),
	}},
	{Contents: `[]`, Ops: []manipulation{
		op("addConfigSetting", "vendor-dir", "lib"),
	}},
}

func sourceName(auth bool) string {
	if auth {
		return "auth.json"
	}
	return "composer.json"
}

func runSource(t *testing.T, dir string, c sourceCase) []string {
	name := sourceName(c.Auth)
	if c.Contents != "" {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(c.Contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	source := NewConfigSource(New(name), c.Auth)
	var out []string
	for _, o := range c.Ops {
		args := make([]any, len(o.Args))
		for i, raw := range o.Args {
			v, err := phpjson.Decode(raw, true)
			if err != nil {
				t.Fatal(err)
			}
			args[i] = v
		}
		if err := callSource(source, o.Method, args); err != nil {
			out = append(out, "error: "+err.Error())
		}
		out = append(out, fileState(name))
	}
	return out
}

func fileState(name string) string {
	data, err := os.ReadFile(name)
	if err != nil {
		return "missing"
	}
	info, _ := os.Stat(name)
	return fmt.Sprintf("%o\n%s", info.Mode().Perm(), data)
}

func callSource(s *ConfigSource, method string, a []any) error {
	switch method {
	case "addConfigSetting":
		return s.AddConfigSetting(str(a[0]), a[1])
	case "removeConfigSetting":
		return s.RemoveConfigSetting(str(a[0]))
	case "addLink":
		return s.AddLink(str(a[0]), str(a[1]), str(a[2]))
	case "removeLink":
		return s.RemoveLink(str(a[0]), str(a[1]))
	case "addRepository":
		return s.AddRepository(str(a[0]), a[1], a[2].(bool))
	case "insertRepository":
		return s.InsertRepository(str(a[0]), a[1], str(a[2]), num(a[3]))
	case "setRepositoryUrl":
		return s.SetRepositoryURL(str(a[0]), str(a[1]))
	case "removeRepository":
		return s.RemoveRepository(str(a[0]))
	case "addProperty":
		return s.AddProperty(str(a[0]), a[1])
	case "removeProperty":
		return s.RemoveProperty(str(a[0]))
	}
	panic("unknown method " + method)
}

func TestConfigSourceMatchesComposer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes differ on Windows")
	}
	base := t.TempDir()
	var input []map[string]any
	for i, c := range sourceCases {
		dir := filepath.Join(base, "php", strconv.Itoa(i))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		ops := []map[string]any{}
		for _, o := range c.Ops {
			args := make([]string, len(o.Args))
			for j, a := range o.Args {
				args[j] = string(a)
			}
			ops = append(ops, map[string]any{"method": o.Method, "args": args})
		}
		input = append(input, map[string]any{"dir": dir, "name": sourceName(c.Auth), "contents": c.Contents, "auth": c.Auth, "ops": ops})
	}
	var want [][]string
	testphp.Composer(t, `$out = [];
		$state = function ($name) {
			clearstatcache();
			if (!file_exists($name)) {
				return 'missing';
			}
			return sprintf("%o\n%s", fileperms($name) & 0777, file_get_contents($name));
		};
		foreach ($input as $case) {
			chdir($case['dir']);
			if ($case['contents'] !== '') {
				file_put_contents($case['name'], $case['contents']);
				chmod($case['name'], 0644);
			}
			$source = new Composer\Config\JsonConfigSource(new Composer\Json\JsonFile($case['name']), $case['auth']);
			$row = [];
			foreach ($case['ops'] as $op) {
				$args = array_map(fn ($a) => json_decode($a, true), $op['args']);
				try {
					$source->{$op['method']}(...$args);
				} catch (\Throwable $e) {
					$row[] = 'error: '.$e->getMessage();
				}
				$row[] = $state($case['name']);
			}
			$out[] = $row;
		}
		echo json_encode($out);`, input, &want)
	for i, c := range sourceCases {
		dir := filepath.Join(base, "go", strconv.Itoa(i))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		got := runSource(t, dir, c)
		if g, w := mustJSON(got), mustJSON(want[i]); g != w {
			t.Errorf("case %d:\n got  %s\n want %s", i, g, w)
		}
	}
}

func mustJSON(v any) string {
	out, _ := json.MarshalIndent(v, "", "  ")
	return string(out)
}
