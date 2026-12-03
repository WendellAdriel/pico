package parity

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// configCase is a sequence of config command lines run in one directory tree. Files and Env may use
// {root}; Dir is where the commands run, relative to the root.
type configCase struct {
	name  string
	files map[string]string
	env   []string
	dir   string
	steps [][]string
}

const sampleProject = `{
    "name": "a/b",
    "require": {
        "php": ">=8.2"
    }
}
`

var configCases = []configCase{
	{name: "read", files: map[string]string{"project/composer.json": sampleProject}, steps: [][]string{
		{"config", "--list"},
		{"config", "--list", "--source"},
		{"config", "vendor-dir"},
		{"config", "vendor-dir", "--absolute"},
		{"config", "bin-dir", "--source"},
		{"config", "cache-files-maxsize"},
		{"config", "allow-plugins"},
		{"config", "platform"},
		{"config", "github-protocols"},
		{"config", "audit"},
		{"config", "policy"},
		{"config", "repositories"},
		{"config", "repo"},
		{"config", "repositories.packagist.org"},
		{"config", "repositories.nope"},
		{"config", "type"},
		{"config", "type", "--source"},
		{"config", "name", "--source"},
		{"config", "homepage"},
		{"config", "prefer-stable"},
		{"config", "require"},
		{"config", "nope"},
		{"config", "audit.abandoned"},
		{"config", "audit.nope"},
		{"config"},
	}},
	{name: "settings", files: map[string]string{"project/composer.json": sampleProject}, steps: [][]string{
		{"config", "process-timeout", "600"},
		{"config", "process-timeout", "abc"},
		{"config", "process-timeout", "1", "2"},
		{"config", "cache-ttl", "1e3"},
		{"config", "process-timeout", "1e30"},
		{"config", "cache-files-ttl", "99999999999999999999"},
		{"config", "sort-packages", "true"},
		{"config", "optimize-autoloader", "0"},
		{"config", "sort-packages", "yes"},
		{"config", "store-auths", "prompt"},
		{"config", "discard-changes", "stash"},
		{"config", "bump-after-update", "no-dev"},
		{"config", "platform-check", "false"},
		{"config", "use-parent-dir", "true"},
		{"config", "preferred-install", "dist"},
		{"config", "preferred-install.foo/*", "source"},
		{"config", "preferred-install.bar/*", "nope"},
		{"config", "allow-plugins.foo/bar", "true"},
		{"config", "allow-plugins.foo/*", "maybe"},
		{"config", "github-protocols", "https", "ssh"},
		{"config", "github-protocols", "http"},
		{"config", "github-domains", "github.com", "gh.example.org"},
		{"config", "audit.ignore-severity", "low", "urgent"},
		{"config", "cache-files-maxsize", "1G"},
		{"config", "cache-files-maxsize", "lots"},
		{"config", "cafile", "/does/not/exist"},
		{"config", "autoloader-suffix", "null"},
		{"config", "bin-compat", "proxy"},
		{"config", "disable-tls", "true"},
		{"config", "disable-tls", "false"},
		{"config", "--unset", "disable-tls"},
		{"config", "--unset", "sort-packages"},
		{"config", "--unset", "preferred-install.foo/*"},
		{"config", "--unset", "name", "x"},
		{"config", "platform.php", "8.2.0"},
		{"config", "platform.ext-foo", "false"},
		{"config", "--unset", "platform.php"},
		{"config", "--unset", "platform"},
		{"config", "--list"},
		{"config", "nope.key", "value"},
	}},
	{name: "policy and audit", files: map[string]string{"project/composer.json": sampleProject}, steps: [][]string{
		{"config", "audit.ignore", "CVE-1", "CVE-2"},
		{"config", "--merge", "audit.ignore", "CVE-3"},
		{"config", "--json", "audit.ignore-abandoned", `{"a/b": "reason"}`},
		{"config", "--merge", "audit.ignore-abandoned", "c/d"},
		{"config", "--json", "audit.ignore", `"text"`},
		{"config", "audit.abandoned", "report"},
		{"config", "audit.abandoned", "loud"},
		{"config", "policy.advisories.block", "false"},
		{"config", "policy.advisories.audit", "ignore"},
		{"config", "policy.malware.block-scope", "install"},
		{"config", "policy.cooldown.period", "7 days"},
		{"config", "policy.cooldown.period", "1.5"},
		{"config", "policy.cooldown.period", "600"},
		{"config", "policy.advisories.ignore", "CVE-9"},
		{"config", "--merge", "policy.advisories.ignore", "CVE-10"},
		{"config", "--json", "policy.advisories.ignore-id", `{"GHSA-1": "why"}`},
		{"config", "policy.ignore-unreachable", "audit", "install"},
		{"config", "policy.ignore-unreachable", "audit", "nope"},
		{"config", "policy.ignore-unreachable", "true"},
		{"config", "policy.mylist", "true"},
		{"config", "policy.mylist.block", "maybe"},
		{"config", "policy.mylist.audit", "report"},
		{"config", "policy.mylist.ignore", "x/y"},
		{"config", "policy.ignored", "true"},
		{"config", "policy.packages.block", "true"},
		{"config", "policy.mylist.sources", "x"},
		{"config", "policy"},
		{"config", "--list"},
		{"config", "--unset", "policy.mylist"},
		{"config", "--unset", "audit"},
		{"config", "--unset", "policy"},
	}},
	{name: "properties", files: map[string]string{"project/composer.json": sampleProject}, steps: [][]string{
		{"config", "name", "c/d"},
		{"config", "description", "A <b>package</b>"},
		{"config", "minimum-stability", "rc"},
		{"config", "minimum-stability", "foo"},
		{"config", "minimum-stability", "dev", "beta"},
		{"config", "keywords", "a", "b"},
		{"config", "license", "MIT"},
		{"config", "prefer-stable", "true"},
		{"config", "keywords"},
		{"config", "minimum-stability", "--source"},
		{"config", "--unset", "keywords"},
		{"config", "extra.foo.bar", "baz"},
		{"config", "extra.list", "--json", "[1, 2]"},
		{"config", "--merge", "--json", "extra.list", "[3]"},
		{"config", "--merge", "--json", "extra.foo", `{"qux": true}`},
		{"config", "extra.foo"},
		{"config", "extra.foo.bar"},
		{"config", "extra.missing"},
		{"config", "extra.bad", "--json", "{nope"},
		{"config", "suggest.x/y", "some", "reason"},
		{"config", "suggest.x/y"},
		{"config", "--unset", "suggest.x/y"},
		{"config", "--unset", "extra"},
		{"config", "scripts.test", "phpunit"},
		{"config", "scripts.multi", "a", "b"},
		{"config", "--unset", "scripts.multi"},
		{"config", "--unset", "require"},
		{"config", "require.foo/bar", "1.0"},
	}},
	{name: "repositories", files: map[string]string{"project/composer.json": sampleProject}, steps: [][]string{
		{"config", "repositories.foo", "vcs", "https://example.org/foo"},
		{"config", "repo.bar", `{"type": "path", "url": "../bar"}`},
		{"config", "--append", "repositories.baz", "composer", "https://repo.example.org"},
		{"config", "repo.packagist.org", "false"},
		{"config", "repo.qux", "TRUE"},
		{"config", "repo.qux", "a", "b", "c"},
		{"config", "repositories"},
		{"config", "repositories.foo"},
		{"config", "repositories.foo", "--source"},
		{"config", "--list"},
		{"config", "--unset", "repositories.foo"},
		{"config", "--unset", "repo.packagist.org"},
		{"config", "repositories"},
	}},
	{name: "auth", files: map[string]string{"project/composer.json": sampleProject}, steps: [][]string{
		{"config", "http-basic.example.org", "user", "pass"},
		{"config", "bearer.example.org", "token"},
		{"config", "github-oauth.ghe.example.org", "abc"},
		{"config", "github-oauth.github.com", "a", "b"},
		{"config", "gitlab-token.gitlab.example.org", "user", "token"},
		{"config", "bitbucket-oauth.bitbucket.org", "key"},
		{"config", "custom-headers.example.org", "X-A: 1", "X-B: 2"},
		{"config", "custom-headers.example.org", "nope"},
		{"config", "forgejo-token.codeberg.org", "user", "token"},
		{"config", "--list", "--source"},
		{"config", "http-basic"},
		{"config", "--unset", "bearer.example.org"},
	}},
	{name: "global", files: map[string]string{"project/composer.json": sampleProject}, steps: [][]string{
		{"config", "--global", "--list"},
		{"config", "-g", "process-timeout", "100"},
		{"config", "-g", "github-oauth.github.com", "token"},
		{"config", "-g", "name", "x"},
		{"config", "-g", "extra.foo", "x"},
		{"config", "-g", "repo.foo", "vcs", "https://x.example.org"},
		{"config", "-g", "--list", "--source"},
		{"config", "--list", "--source"},
		{"config", "process-timeout", "--source"},
		{"config", "--global", "--file", "x.json", "--list"},
		{"config", "-g", "--unset", "process-timeout"},
		{"config", "-g", "home"},
		{"config", "-g", "data-dir"},
	}},
	{name: "global files", files: map[string]string{
		"project/composer.json": `{"config": {"vendor-dir": "lib", "home": "/x"}, "repositories": [{"type": "vcs", "url": "https://p.example.org"}]}`,
		"home/composer/config.json": `{"config": {"vendor-dir": "global-vendor", "bin-dir": "{$vendor-dir}/b", "github-domains": ["ghe.example.org"]},
			"repositories": {"g": {"type": "vcs", "url": "https://g.example.org"}}}`,
		"home/composer/auth.json": `{"github-oauth": {"github.com": "t1"}, "vendor-dir": "auth-vendor"}`,
		"project/auth.json":       `{"bearer": {"example.org": "t2"}, "process-timeout": 5}`,
	}, steps: [][]string{
		{"config", "--list", "--source"},
		{"config", "vendor-dir", "--source"},
		{"config", "bin-dir", "--absolute"},
		{"config", "github-domains", "--source"},
		{"config", "process-timeout", "--source"},
		{"config", "-g", "--list"},
	}},
	{name: "environment", files: map[string]string{"project/composer.json": sampleProject, "project/custom.json": "{\n    \"name\": \"x/y\"\n}\n"},
		env: []string{"COMPOSER_VENDOR_DIR=env-vendor", "COMPOSER_AUTH={\"bearer\": {\"x.org\": \"t\"}, \"home\": \"h\"}", "COMPOSER_PROCESS_TIMEOUT=7"},
		steps: [][]string{
			{"config", "vendor-dir", "--source"},
			{"config", "process-timeout", "--source"},
			{"config", "bearer", "--source"},
			{"config", "--list", "--source"},
			{"config", "--file", "custom.json", "name"},
			{"config", "--file", "custom.json", "name", "z/z"},
			{"config", "-f", "missing.json", "name"},
		}},
	{name: "custom composer file", files: map[string]string{"project/custom.json": "{\n    \"name\": \"x/y\"\n}\n"},
		env: []string{"COMPOSER=custom.json"}, steps: [][]string{
			{"config", "name"},
			{"config", "sort-packages", "true"},
			{"config", "http-basic.example.org", "u", "p"},
		}},
	{name: "policy files", files: map[string]string{"project/composer.json": sampleProject, "project/other.json": sampleProject}, steps: [][]string{
		{"policy", "--global", "add-source", "my-list", "url", "https://example.org/one.json"},
		{"policy", "-g", "add-source", "my-list", "url", "https://example.org/two.json"},
		{"policy", "--file", "other.json", "add-source", "my-list", "url", "https://example.org/three.json"},
		{"policy", "-f", "missing.json", "add-source", "my-list", "url", "https://example.org/four.json"},
	}},
	{name: "no project", files: map[string]string{"project/.keep": ""}, steps: [][]string{
		{"config", "vendor-dir"},
		{"config", "--list"},
	}},
	{name: "home project", files: map[string]string{"home/composer/.keep": ""}, dir: "home/composer", steps: [][]string{
		{"config", "vendor-dir"},
		{"config", "name", "a/b"},
	}},
	{name: "invalid files", files: map[string]string{"project/composer.json": "{\"name\": }", "home/composer/config.json": `{"config": {"process-timeout": "x"}}`}, steps: [][]string{
		{"config", "--list"},
		{"config", "vendor-dir"},
		{"config", "sort-packages", "true"},
	}},
	{name: "list with invalid json", files: map[string]string{"project/composer.json": "{\n    \"name\": \"a/b\",\n}\n"},
		env: []string{"GITHUB_ACTIONS=1"}, steps: [][]string{
			{"list", "--raw"},
			{"nope"},
			{"--no-plugins", "about", "--format=json"},
		}},
	{name: "list with invalid first line", files: map[string]string{"project/composer.json": "{nope"},
		env: []string{"GITHUB_ACTIONS=1"}, steps: [][]string{
			{"help", "config", "--format=json"},
		}},
	{name: "invalid settings", files: map[string]string{"project/composer.json": `{"config": {"bin-compat": "nope", "cache-files-maxsize": "big"}}`}, steps: [][]string{
		{"config", "--list"},
		{"config", "bin-compat"},
		{"config", "vendor-dir"},
		{"config", "cache-files-maxsize"},
	}},
}

func TestConfigMatchesComposer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes and paths differ on Windows")
	}
	oracle := pinnedOracle(t)
	pico := buildPico(t)
	for _, c := range configCases {
		t.Run(c.name, func(t *testing.T) {
			composerRoot, picoRoot := setUpConfigCase(t, c), setUpConfigCase(t, c)
			for i, args := range c.steps {
				want := runConfigStep(t, Oracle{PHP: oracle.PHP, Phar: oracle.Phar}, composerRoot, c, args)
				got := runConfigStep(t, Oracle{PHP: pico}, picoRoot, c, args)
				label := fmt.Sprintf("step %d %q", i, args)
				if got.ExitCode != want.ExitCode {
					t.Errorf("%s: exit code %d, Composer %d\n pico stderr %s\n composer stderr %s", label, got.ExitCode, want.ExitCode, got.Stderr, want.Stderr)
				}
				compareText(t, label+" stdout", normalizeRoot(got.Stdout, picoRoot), normalizeRoot(want.Stdout, composerRoot))
				compareText(t, label+" files", snapshot(t, picoRoot), snapshot(t, composerRoot))
			}
		})
	}
}

func setUpConfigCase(t *testing.T, c configCase) string {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{"home/composer", "project"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, contents := range c.files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.ReplaceAll(contents, "{root}", root)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func runConfigStep(t *testing.T, o Oracle, root string, c configCase, args []string) Result {
	t.Helper()
	o.Home = filepath.Join(root, "home")
	for _, kv := range c.env {
		o.Env = append(o.Env, strings.ReplaceAll(kv, "{root}", root))
	}
	dir := c.dir
	if dir == "" {
		dir = "project"
	}
	var result Result
	var err error
	if o.Phar != "" {
		result, err = o.Run(context.Background(), filepath.Join(root, dir), args...)
	} else {
		result, err = o.runBinary(context.Background(), filepath.Join(root, dir), args...)
	}
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// normalizeRoot replaces the case's temporary directory, and its resolved form, with {root}.
func normalizeRoot(text, root string) string {
	if resolved, err := filepath.EvalSymlinks(root); err == nil && resolved != root {
		text = strings.ReplaceAll(text, resolved, "{root}")
	}
	return strings.ReplaceAll(text, root, "{root}")
}

// snapshot lists every file under root with its permissions and contents.
func snapshot(t *testing.T, root string) string {
	t.Helper()
	var entries []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path) // #nosec G122 -- the test's own temporary directory.
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		entries = append(entries, fmt.Sprintf("== %s %o\n%s", filepath.ToSlash(rel), info.Mode().Perm(), normalizeRoot(string(data), root)))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(entries)
	return strings.Join(entries, "\n")
}
