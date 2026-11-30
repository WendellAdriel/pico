package composerconfig

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
	"github.com/WendellAdriel/pico/internal/ui"
)

// factoryCase describes a run of Factory::createConfig, or of createComposer when Project is set. Paths in
// Env and Files may use {root}, the case's temporary directory.
type factoryCase struct {
	Env     map[string]string `json:"env"`
	Files   map[string]string `json:"files"`
	Cwd     string            `json:"cwd"`
	Project bool              `json:"project"`
}

var sourceKeys = []string{"vendor-dir", "bin-dir", "process-timeout", "home", "cache-dir", "data-dir", "github-oauth", "github-oauth.github.com", "bearer", "htaccess-protect", "preferred-install", "preferred-install*", "repositories.foo", "audit"}

var factoryCases = []factoryCase{
	{Env: map[string]string{"HOME": "{root}/u"}},
	{Env: map[string]string{"HOME": "{root}/u", "XDG_CONFIG_HOME": "{root}/xc", "XDG_CACHE_HOME": "{root}/xcache", "XDG_DATA_HOME": "{root}/xd"}},
	{Env: map[string]string{"HOME": "{root}/u/", "XDG_RUNTIME_DIR": "/x"}, Files: map[string]string{"u/.composer/cache/x": ""}},
	{
		Env: map[string]string{
			"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h", "COMPOSER_AUTH": `{"bearer": {"h": "t"}, "foo": 1}`,
			"COMPOSER_VENDOR_DIR": "env-vendor/", "COMPOSER_PROCESS_TIMEOUT": "12abc", "COMPOSER_HTACCESS_PROTECT": "0",
			"COMPOSER_AUDIT_ABANDONED": "ignore", "COMPOSER_POLICY": "0", "COMPOSER_CACHE_DIR": "$HOME/cc",
		},
		Files: map[string]string{
			"h/config.json": `{"config": {
				"bin-dir": "{$vendor-dir}/b", "process-timeout": 500, "cache-files-maxsize": "1.5G",
				"github-protocols": ["git", "https"], "preferred-install": {"a/*": "source"}, "allow-plugins": {"x/y": true},
				"github-domains": ["github.com", "gh.example"], "audit": {"ignore": ["CVE-1"], "abandoned": "report"},
				"policy": {"advisories": {"ignore": {"CVE-2": "r"}}, "ignore-unreachable": true}, "cache-files-ttl": "60",
				"autoloader-suffix": "", "data-dir": "~/data", "archive-dir": "{$home}/{$vendor-dir}"
			}, "repositories": [{"type": "vcs", "url": "https://x"}, {"packagist.org": false}]}`,
			"h/auth.json": `{"github-oauth": {"github.com": "tok"}, "vendor-dir": "from-auth"}`,
		},
	},
	{
		Env: map[string]string{"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h", "COMPOSER_AUTH": `{"http-basic": {"example.org": {"username": "u"}}}`},
		Files: map[string]string{
			"h/config.json": `{"config": {"process-timeout": "abc", "preferred-install": "source", "repositories": 1}, "repositories": {"packagist": false, "a": {"type": "composer", "url": "https://mirror.packagist.org"}}}`,
		},
	},
	{Env: map[string]string{"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h", "COMPOSER_AUTH": `{"bearer": `}},
	{Env: map[string]string{"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h", "COMPOSER_AUTH": `null`}},
	{Env: map[string]string{"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h", "COMPOSER_AUTH": `"x"`}},
	{Env: map[string]string{"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h"}, Files: map[string]string{"h/auth.json": `"x"`}},
	{Env: map[string]string{"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h", "COMPOSER_PROCESS_TIMEOUT": "1e30"}},
	{Env: map[string]string{"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h"}, Files: map[string]string{"h/config.json": `{"config": {"bin-compat": "foo"}}`}},
	{Env: map[string]string{"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h", "COMPOSER_DISCARD_CHANGES": "bad"}},
	{Env: map[string]string{"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h"}, Files: map[string]string{"h/config.json": `{"config": {"github-protocols": ["http"]}}`}},
	{Env: map[string]string{"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h"}, Files: map[string]string{"h/config.json": `{"config": {"cache-files-maxsize": "lots"}}`}},
	{Env: map[string]string{"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h"}, Files: map[string]string{"h/config.json": `{"config": `}},
	{Env: map[string]string{"COMPOSER_HOME": ""}},
	{Env: map[string]string{
		"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h", "COMPOSER_BIN_DIR": "b/", "COMPOSER_CACHE_FILES_DIR": "cf", "COMPOSER_CACHE_REPO_DIR": "%HOME%/cr",
		"COMPOSER_CACHE_VCS_DIR": "~/cv", "COMPOSER_DATA_DIR": "/d", "COMPOSER_CAFILE": "/ca.pem", "COMPOSER_CAPATH": "/certs/", "COMPOSER_CACHE_READ_ONLY": "1",
		"COMPOSER_BIN_COMPAT": "full", "COMPOSER_DISCARD_CHANGES": "stash", "COMPOSER_SECURITY_BLOCKING_ABANDONED": "on", "COMPOSER_POLICY": "1",
	}, Files: map[string]string{"h/config.json": `{"config": {"policy": false, "cache-read-only": "false"}}`}},
	{Env: map[string]string{"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h", "COMPOSER_SECURITY_BLOCKING_ABANDONED": "maybe"}},
	{Env: map[string]string{"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h", "COMPOSER_AUDIT_ABANDONED": "loud"}},
	{Env: map[string]string{"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h", "COMPOSER_DISCARD_CHANGES": "0", "COMPOSER_CACHE_READ_ONLY": "false", "COMPOSER_HTACCESS_PROTECT": ""}},
	{
		Env: map[string]string{"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h", "COMPOSER_AUTH": `{"gitlab-token": {"g": "t"}, "home": "x"}`},
		Cwd: "p", Project: true,
		Files: map[string]string{
			"h/config.json": `{"config": {"preferred-install": "dist", "github-oauth": {"github.com": "global"}}}`,
			"p/composer.json": `{"name": "a/b", "config": {"home": "x", "vendor-dir": "v", "cache-dir": "~/c", "preferred-install": {"b/*": "dist", "*": "source"},
				"github-oauth": {"other.com": "local"}}, "repositories": {"packagist": false, "foo": {"type": "path", "url": "../p"}, "0": {"type": "vcs", "url": "https://y"}}}`,
			"p/auth.json": `{"http-basic": {"example.org": {"username": "u", "password": "p"}}, "foo": 1}`,
		},
	},
	{Env: map[string]string{"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h"}, Cwd: "p", Project: true, Files: map[string]string{"p/x": ""}},
	{Env: map[string]string{"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h", "COMPOSER": "custom.json"}, Cwd: "p", Project: true, Files: map[string]string{"p/x": ""}},
	{Env: map[string]string{"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h"}, Cwd: "p", Project: true, Files: map[string]string{"p/composer.json": `{"name": 5}`}},
}

type factoryResult struct {
	Error    string            `json:"error"`
	Messages string            `json:"messages"`
	Raw      string            `json:"raw"`
	Sources  map[string]string `json:"sources"`
	All      string            `json:"all"`
	Relative string            `json:"relative"`
	Files    []string          `json:"files"`
	// Layers are the config's merges, for TestLayersRebuildTheConfig.
	Layers []Layer `json:"-"`
}

func (c factoryCase) env(root string) map[string]string {
	env := map[string]string{}
	for k, v := range c.Env {
		env[k] = strings.ReplaceAll(v, "{root}", root)
	}
	return env
}

func setUpCase(t *testing.T, root string, c factoryCase) string {
	t.Helper()
	for name, contents := range c.Files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(root, c.Cwd)
}

func listFiles(t *testing.T, root string) []string {
	t.Helper()
	files := []string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path) // #nosec G122 -- the test's own temporary directory.
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		files = append(files, filepath.ToSlash(rel)+": "+string(data))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(files)
	return files
}

type bufferOutput struct{ text strings.Builder }

// WriteErrorAt keeps style tags, as BufferIO does for styles it does not know, but drops the closing </>.
func (b *bufferOutput) WriteErrorAt(_ ui.Verbosity, message string) {
	b.text.WriteString(strings.ReplaceAll(message, "</>", "") + "\n")
}

func runFactory(t *testing.T, root string, c factoryCase) factoryResult {
	cwd := setUpCase(t, root, c)
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)
	env := c.env(root)
	out := &bufferOutput{}
	factory := &Factory{
		Env: func(name string) (string, bool) {
			v, ok := env[name]
			return v, ok
		},
		Environ: func() []string {
			var list []string
			for k, v := range env {
				list = append(list, k+"="+v)
			}
			return list
		},
		IO: out,
	}
	result := factoryResult{Sources: map[string]string{}}
	err := func() error {
		var config *Config
		if c.Project {
			file, err := ComposerFile(factory.Env)
			if err != nil {
				return err
			}
			project, err := factory.LoadProject(file, cwd, false)
			if err != nil {
				return err
			}
			config = project.Config
		} else {
			var err error
			if config, err = factory.CreateConfig(cwd); err != nil {
				return err
			}
		}
		result.Raw = encode(t, config.Raw())
		for _, key := range sourceKeys {
			source, err := config.SourceOf(key)
			if err != nil {
				return err
			}
			result.Sources[key] = source
		}
		all, err := config.All(0)
		if err != nil {
			return err
		}
		result.All = encode(t, all)
		relative, err := config.All(RelativePaths)
		if err != nil {
			return err
		}
		result.Relative = encode(t, relative)
		result.Layers = config.Layers()
		return nil
	}()
	if err != nil {
		result.Error = err.Error()
	}
	result.Messages = out.text.String()
	result.Files = listFiles(t, root)
	return result
}

// fields returns each part of a result as text, with the case's root directory replaced.
func fields(r factoryResult, root string) map[string]string {
	out := map[string]string{}
	data, _ := json.Marshal(r)
	var parts map[string]json.RawMessage
	_ = json.Unmarshal(data, &parts)
	for name, part := range parts {
		out[name] = strings.ReplaceAll(string(part), root, "{root}")
	}
	return out
}

func encode(t *testing.T, v any) string {
	t.Helper()
	s, err := phpjson.Encode(v, phpjson.UnescapedSlashes)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestFactoryMatchesComposer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Composer's home lookup differs on Windows")
	}
	base := t.TempDir()
	var input []map[string]any
	for i, c := range factoryCases {
		root := filepath.Join(base, "php", strconv.Itoa(i))
		cwd := setUpCase(t, root, c)
		if err := os.MkdirAll(cwd, 0o755); err != nil {
			t.Fatal(err)
		}
		input = append(input, map[string]any{"root": root, "cwd": cwd, "env": c.env(root), "project": c.Project})
	}
	var want []factoryResult
	testphp.Composer(t, `use Composer\Util\Platform;
		$list = function ($root) {
			$files = [];
			$it = new RecursiveIteratorIterator(new RecursiveDirectoryIterator($root, FilesystemIterator::SKIP_DOTS));
			foreach ($it as $file) {
				$files[] = substr($file->getPathname(), strlen($root) + 1).': '.file_get_contents($file->getPathname());
			}
			sort($files);
			return $files;
		};
		$out = [];
		foreach ($input['cases'] as $case) {
			foreach (array_keys(getenv()) as $name) {
				Platform::clearEnv($name);
			}
			foreach ($case['env'] as $name => $value) {
				Platform::putEnv($name, $value);
			}
			chdir($case['cwd']);
			$io = new Composer\IO\BufferIO('', Symfony\Component\Console\Output\OutputInterface::VERBOSITY_DEBUG);
			$row = ['error' => '', 'raw' => '', 'all' => '', 'relative' => ''];
			$sources = [];
			try {
				if ($case['project']) {
					$config = (new Composer\Factory)->createComposer($io, null, true, $case['cwd'], false)->getConfig();
				} else {
					$config = Composer\Factory::createConfig($io, $case['cwd']);
				}
				$row['raw'] = json_encode($config->raw(), JSON_UNESCAPED_SLASHES);
				foreach ($input['keys'] as $key) {
					$sources[$key] = $config->getSourceOfValue($key);
				}
				$row['all'] = json_encode($config->all(), JSON_UNESCAPED_SLASHES);
				$row['relative'] = json_encode($config->all(Composer\Config::RELATIVE_PATHS), JSON_UNESCAPED_SLASHES);
			} catch (\Throwable $e) {
				$row['error'] = $e->getMessage();
			}
			$row['sources'] = (object) $sources;
			$row['messages'] = preg_replace('{^Checked (CA file|directory) .*\n}m', '', $io->getOutput());
			$row['files'] = $list($case['root']);
			$out[] = $row;
		}
		echo json_encode($out);`, map[string]any{"cases": input, "keys": sourceKeys}, &want)
	for i, c := range factoryCases {
		root := filepath.Join(base, "go", strconv.Itoa(i))
		got := runFactory(t, root, c)
		phpRoot := filepath.Join(base, "php", strconv.Itoa(i))
		g, w := fields(got, root), fields(want[i], phpRoot)
		var gotError, wantError string
		_ = json.Unmarshal([]byte(g["error"]), &gotError)
		_ = json.Unmarshal([]byte(w["error"]), &wantError)
		if sameError(gotError, wantError) {
			g["error"] = w["error"]
		}
		for _, name := range slices.Sorted(maps.Keys(w)) {
			if g[name] != w[name] {
				t.Errorf("case %d %s:\n got  %s\n want %s", i, name, g[name], w[name])
			}
		}
	}
}

// pico.auth.yaml loads as the project's auth.json would, between the global auth.json and COMPOSER_AUTH,
// and when both files exist the project's auth.json is ignored with a warning.
func TestPicoAuthYAMLLoads(t *testing.T) {
	env := map[string]string{"HOME": "{root}/u", "COMPOSER_HOME": "{root}/h", "COMPOSER_AUTH": `{"bearer": {"env.test": "e"}}`}
	global := `{"github-oauth": {"github.com": "global"}, "bearer": {"yaml.test": "global"}}`
	json := factoryCase{Env: env, Cwd: "p", Project: true, Files: map[string]string{
		"h/auth.json":     global,
		"p/composer.json": `{"name": "a/b"}`,
		"p/auth.json":     `{"bearer": {"yaml.test": "local", "env.test": "local"}, "http-basic": {"example.org": {"username": "u", "password": "p"}}}`,
	}}
	yaml := factoryCase{Env: env, Cwd: "p", Project: true, Files: map[string]string{
		"h/auth.json":      global,
		"p/composer.json":  `{"name": "a/b"}`,
		"p/pico.auth.yaml": "yaml.test:\n  bearer: local\nenv.test:\n  bearer: local\nexample.org:\n  username: u\n  password: p\n",
	}}
	want := runFactory(t, t.TempDir(), json)
	got := runFactory(t, t.TempDir(), yaml)
	if want.Error != "" || got.Error != "" {
		t.Fatalf("errors: %q, %q", want.Error, got.Error)
	}
	for _, field := range []string{"Raw", "All"} {
		w, g := fields(want, ""), fields(got, "")
		if w[field] != g[field] {
			t.Errorf("%s\n got %s\nwant %s", field, g[field], w[field])
		}
	}
	if !strings.Contains(got.All, `"env.test":"e"`) || !strings.Contains(got.All, `"yaml.test":"local"`) {
		t.Errorf("precedence: %s", got.All)
	}

	yaml.Files["p/auth.json"] = `{"bearer": {"other.test": "ignored"}}`
	both := runFactory(t, t.TempDir(), yaml)
	if strings.Contains(both.All, "ignored") || !strings.Contains(both.Messages, "Ignoring") {
		t.Errorf("auth.json was read, or no warning: %s\n%s", both.All, both.Messages)
	}
}

// Replaying a loaded config's layers in Composer's Config gives what Factory builds: values, paths and sources.
func TestLayersRebuildTheConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Composer's home lookup differs on Windows")
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	var input []map[string]any
	for i, c := range factoryCases {
		root := filepath.Join(base, strconv.Itoa(i))
		result := runFactory(t, root, c)
		if result.Error != "" {
			continue
		}
		layers := make([]map[string]any, len(result.Layers))
		for j, layer := range result.Layers {
			layers[j] = map[string]any{"source": layer.Source, "data": json.RawMessage(encode(t, layer.Data))}
		}
		input = append(input, map[string]any{"case": i, "cwd": filepath.Join(root, c.Cwd), "env": c.env(root), "project": c.Project, "layers": layers})
	}
	t.Chdir(wd)
	var mismatches []string
	testphp.Composer(t, `use Composer\Util\Platform;
		$describe = function (Composer\Config $config) use ($input) {
			$sources = [];
			foreach ($input['keys'] as $key) {
				$sources[$key] = $config->getSourceOfValue($key);
			}
			return json_encode([$config->raw(), $config->all(), $config->all(Composer\Config::RELATIVE_PATHS), $sources], JSON_UNESCAPED_SLASHES);
		};
		$out = [];
		foreach ($input['cases'] as $case) {
			foreach (array_keys(getenv()) as $name) {
				Platform::clearEnv($name);
			}
			foreach ($case['env'] as $name => $value) {
				Platform::putEnv($name, $value);
			}
			chdir($case['cwd']);
			$io = new Composer\IO\NullIO();
			$config = $case['project']
				? (new Composer\Factory)->createComposer($io, null, true, $case['cwd'], false)->getConfig()
				: Composer\Factory::createConfig($io, $case['cwd']);
			$replayed = new Composer\Config(true, $case['cwd']);
			foreach ($case['layers'] as $layer) {
				$replayed->merge($layer['data'], $layer['source']);
			}
			if ($describe($config) !== $describe($replayed)) {
				$out[] = 'case '.$case['case'].":\n".$describe($replayed)."\n".$describe($config);
			}
		}
		echo json_encode($out);`, map[string]any{"cases": input, "keys": sourceKeys}, &mismatches)
	for _, mismatch := range mismatches {
		t.Error(mismatch)
	}
	if len(input) < 10 {
		t.Fatalf("only %d cases loaded", len(input))
	}
}
