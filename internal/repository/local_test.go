package repository

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
)

type localRun struct {
	Env   map[string]string `json:"env"`
	Repos []string          `json:"repos"`
}

type localResult struct {
	Name     string   `json:"name"`
	Packages []string `json:"packages"`
	Error    string   `json:"error"`
	Previous string   `json:"previous"`
}

const localScript = `
use Composer\IO\NullIO;
use Composer\Package\AliasPackage;
use Composer\Package\Dumper\ArrayDumper;
use Composer\Repository\PackageRepository;
use Composer\Repository\PathRepository;
use Composer\Util\Platform;
chdir($input['cwd']);
$io = new NullIO();
$process = new Composer\Util\ProcessExecutor($io);
new Composer\Util\Loop(new Composer\Util\HttpDownloader($io, new Composer\Config(false)), $process);
$dumper = new ArrayDumper();
$out = [];
foreach ($input['runs'] as $run) {
	foreach ($run['env'] as $name => $value) { Platform::putEnv($name, $value); }
	$results = [];
	foreach ($run['repos'] as $json) {
		$config = json_decode($json, true);
		$result = ['name' => '', 'packages' => [], 'error' => '', 'previous' => ''];
		try {
			$repo = $config['type'] === 'path'
				? new PathRepository($config, $io, new Composer\Config(false), null, null, $process)
				: new PackageRepository($config);
			$pkgs = $repo->getPackages();
			$result['name'] = $repo->getRepoName();
			foreach ($pkgs as $p) {
				$result['packages'][] = $p->getName().' '.$p->getVersion().($p instanceof AliasPackage ? ' alias' : '').' '.json_encode($dumper->dump($p), JSON_UNESCAPED_SLASHES);
			}
		} catch (\Exception $e) {
			$result['error'] = $e->getMessage();
			$result['previous'] = $e->getPrevious() ? $e->getPrevious()->getMessage() : '';
		}
		$results[] = $result;
	}
	foreach ($run['env'] as $name => $value) { Platform::clearEnv($name); }
	$out[] = $results;
}
echo json_encode($out);
`

// gitRepo makes dir a git repository with one commit on branch, dated so hashes stay stable.
func gitRepo(t *testing.T, dir, branch string, files map[string]string) {
	t.Helper()
	writeFiles(t, dir, files)
	for _, args := range [][]string{{"init", "-q", "-b", branch}, {"add", "-A"}, {"commit", "-q", "-m", "init"}} {
		git(t, dir, args...)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	env := append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
		"GIT_AUTHOR_DATE=2024-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2024-01-01T00:00:00Z")
	cmd := exec.CommandContext(t.Context(), "git", args...) // #nosec G204 -- fixed git commands in tests.
	cmd.Dir, cmd.Env = dir, env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLocalRepositoriesMatchComposer(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	plain := filepath.ToSlash(filepath.Join(base, "plain"))
	writeFiles(t, plain, map[string]string{
		"a/composer.json":        `{"name":"acme/a","version":"1.0.0","published-time":"2020-01-01"}`,
		"b/composer.json":        `{"name":"acme/b","require":{"acme/a":"^1.0"}}`,
		"c/README":               "no composer.json",
		"broken/x/composer.json": `{"name":"acme/broken",}`,
		"bad/x/composer.json":    `{"name":"acme/bad","version":"1.0.0","require":"acme/a"}`,
		"aliased/composer.json":  `{"name":"acme/aliased","extra":{"branch-alias":{"dev-main":"3.x-dev"}}}`,
	})
	if err := os.MkdirAll(filepath.Join(base, "empty"), 0o750); err != nil {
		t.Fatal(err)
	}
	root := filepath.ToSlash(filepath.Join(base, "root"))
	gitRepo(t, root, "main", map[string]string{
		"composer.json":     `{"name":"acme/root"}`,
		"sub/composer.json": `{"name":"acme/sub"}`,
	})
	other := filepath.ToSlash(filepath.Join(base, "other"))
	gitRepo(t, other, "main", map[string]string{
		"composer.json": `{"name":"acme/other","extra":{"branch-alias":{"dev-main":"1.x-dev"}}}`,
	})
	git(t, other, "checkout", "-q", "-b", "feature-x")
	git(t, other, "commit", "-q", "--allow-empty", "-m", "feature")

	path := func(url string, options string) string {
		config := `{"type":"path","url":` + jsonString(url)
		if options != "" {
			config += `,"options":` + options
		}
		return config + "}"
	}
	runs := []localRun{
		{Repos: []string{
			path(plain+"/*", ""),
			path(plain+"/{a,b}", `{"symlink":false}`),
			path(plain+"/a", `{"reference":"none","relative":true}`),
			path(plain+"/a", `{"reference":"config","versions":{"acme/a":"2.0.0"}}`),
			path(plain+"/b", `{"versions":{"acme/b":"dev-feature"},"reference":"other"}`),
			path(plain+"/aliased", ""),
			path(plain+"/broken/*", ""),
			path(plain+"/bad/*", ""),
			path(plain+"/missing", ""),
			path(base+"/empty/*", ""),
			path(base+"/nowhere/*", ""),
			`{"type":"path"}`,
			path(root, ""),
			path(root+"/sub", `{"reference":"config"}`),
			path(other, ""),
			`{"type":"package","package":{"name":"acme/inline","version":"1.0.0","dist":{"type":"zip","url":"https://example.com/a.zip"}}}`,
			`{"type":"package","package":[{"name":"acme/one","version":"1.0.0"},{"name":"acme/two","version":"dev-main","extra":{"branch-alias":{"dev-main":"2.x-dev"}}}]}`,
			`{"type":"package","package":{"name":"acme/noversion"}}`,
			`{"type":"package","package":[{"name":"acme/one","version":"1.0.0"},{"name":"Bad Name","version":"1.0"}]}`,
			`{"type":"package","package":{"name":"acme/opts","version":"1.0.0","transport-options":{"ssl":{"verify_peer":false}}}}`,
		}},
		{Env: map[string]string{"COMPOSER_ROOT_VERSION": "1.2-dev"}, Repos: []string{
			path(root+"/sub", ""),
			path(plain+"/b", ""),
		}},
	}

	var want [][]localResult
	testphp.Composer(t, localScript, map[string]any{"cwd": root, "runs": runs}, &want)

	t.Chdir(root)
	for i, run := range runs {
		environ := os.Environ()
		for name, value := range run.Env {
			environ = append(environ, name+"="+value)
		}
		for j, config := range run.Repos {
			got := runLocal(t, config, environ)
			assertJSON(t, "run "+run.Repos[j], i, got, want[i][j])
		}
	}
}

func runLocal(t *testing.T, config string, environ []string) localResult {
	t.Helper()
	decoded, err := phpjson.DecodeString(config, true)
	if err != nil {
		t.Fatal(err)
	}
	repoConfig := decoded.(*phpjson.Array)
	result := localResult{Packages: []string{}}
	var repo interface {
		Name() string
		Packages() ([]packages.Interface, error)
	}
	if repoConfig.Value("type") == "path" {
		r, err := NewPath(t.Context(), repoConfig, &quietIO{}, environ)
		if err != nil {
			result.Error = err.Error()
			return result
		}
		repo = r
	} else {
		repo = NewPackage(repoConfig)
	}
	pkgs, err := repo.Packages()
	if err == nil {
		result.Name = repo.Name()
	}
	if err != nil {
		result.Error = err.Error()
		if previous := errors.Unwrap(err); previous != nil {
			result.Previous = previous.Error()
		}
		return result
	}
	result.Packages = dumpAll(pkgs)
	for k, line := range result.Packages {
		result.Packages[k] = strings.TrimRight(line, " ")
	}
	return result
}
