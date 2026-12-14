package repository

import (
	"context"
	"io"
	"net/http/cgi" // #nosec G504 -- serves git http-backend to tests only.
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/vcs"
)

type vcsResult struct {
	Name            string   `json:"name"`
	Packages        []string `json:"packages"`
	Error           string   `json:"error"`
	EmptyReferences []string `json:"emptyReferences"`
	BranchError     bool     `json:"branchError"`
	Output          string   `json:"output"`
}

const vcsScript = `
use Composer\Config;
use Composer\IO\BufferIO;
use Composer\Package\AliasPackage;
use Composer\Package\Dumper\ArrayDumper;
use Composer\Repository\VcsRepository;
use Composer\Util\Loop;
use Composer\Util\ProcessExecutor;
$dumper = new ArrayDumper();
$out = [];
foreach ($input['repos'] as $repoConfig) {
	$io = new BufferIO();
	$config = new Config(false);
	$config->merge(['config' => $input['config']]);
	$process = new ProcessExecutor($io);
	$http = Composer\Factory::createHttpDownloader($io, $config);
	new Loop($http, $process);
	$result = ['name' => '', 'packages' => [], 'error' => '', 'emptyReferences' => [], 'branchError' => false, 'output' => ''];
	$rootRequired = $repoConfig['x-root-required'] ?? null;
	unset($repoConfig['x-root-required']);
	try {
		$repo = new VcsRepository($repoConfig, $io, $config, $http, null, $process);
		if ($rootRequired !== null) {
			$repo->setRootRequiredBranches($rootRequired);
		}
		foreach ($repo->getPackages() as $p) {
			$result['packages'][] = $p->getName().' '.$p->getVersion().($p instanceof AliasPackage ? ' alias' : '').' '.json_encode($dumper->dump($p), JSON_UNESCAPED_SLASHES);
		}
		$result['name'] = $repo->getRepoName();
		$result['emptyReferences'] = $repo->getEmptyReferences();
		$result['branchError'] = $repo->hadInvalidBranches();
	} catch (\Exception $e) {
		$result['error'] = $e->getMessage();
	}
	$result['output'] = str_replace("\r\n", "\n", $io->getOutput());
	$out[] = $result;
}
echo json_encode($out);
`

// gitEnv isolates fixture and reader git commands from the user's git configuration.
func gitEnv() []string {
	return append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...) // #nosec G204 -- fixed git commands in tests.
	cmd.Dir = dir
	cmd.Env = append(gitEnv(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t",
		"GIT_COMMITTER_EMAIL=t@example.com", "GIT_AUTHOR_DATE=2024-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2024-01-01T00:00:00Z")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// commit replaces the working tree's composer.json, or removes it when content is empty, and commits.
func commit(t *testing.T, dir, content, message string) {
	t.Helper()
	path := filepath.Join(dir, "composer.json")
	if content == "" {
		_ = os.Remove(path)
	} else if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", message)
}

// buildVCSFixture makes a repository whose tags and branches cover VcsRepository's import rules.
func buildVCSFixture(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "init", "-q", "-b", "main")
	commit(t, dir, `{"name":"acme/old-name","description":"v1"}`, "one")
	gitIn(t, dir, "tag", "1.0.0")
	gitIn(t, dir, "tag", "v1.0.0")
	gitIn(t, dir, "tag", "-a", "-m", "annotated", "release-1.1.0")
	gitIn(t, dir, "tag", "not-a-version")
	commit(t, dir, `{"name":"acme/lib","version":"2.0.0"}`, "two")
	gitIn(t, dir, "tag", "2.1.0")
	gitIn(t, dir, "tag", "2.0.0")
	gitIn(t, dir, "tag", "3.0.0-dev")
	commit(t, dir, "", "three")
	gitIn(t, dir, "tag", "4.0.0")
	commit(t, dir, `{"name":"acme/lib","require":"broken"}`, "four")
	gitIn(t, dir, "tag", "5.0.0")
	gitIn(t, dir, "branch", "broken")
	commit(t, dir, `{"name":"acme/lib","extra":{"branch-alias":{"dev-main":"6.x-dev"}},"default-branch":false,"published-time":"2020-01-01"}`, "five")
	gitIn(t, dir, "branch", "1.x")
	gitIn(t, dir, "branch", "v2.x")
	gitIn(t, dir, "branch", "feature/a#b")
	gitIn(t, dir, "branch", "release/1.0")
	gitIn(t, dir, "branch", "nested-checkout")
	gitIn(t, dir, "checkout", "-q", "-b", "empty")
	commit(t, dir, "", "empty")
	gitIn(t, dir, "checkout", "-q", "-b", "bad-json")
	commit(t, dir, `{"name":`, "bad json")
	gitIn(t, dir, "checkout", "-q", "main")
}

func TestVCSRepositoryMatchesComposer(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(base, "repos", "lib")
	buildVCSFixture(t, local)
	other := filepath.Join(base, "repos", "other")
	if err := os.MkdirAll(other, 0o750); err != nil {
		t.Fatal(err)
	}
	gitIn(t, other, "init", "-q", "-b", "trunk")
	commit(t, other, `{"name":"acme/other"}`, "one")
	gitIn(t, other, "clone", "-q", "--bare", local, filepath.Join(base, "repos", "lib.git"))

	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(&cgi.Handler{Path: git, Args: []string{"http-backend"}, Stderr: io.Discard, Env: []string{
		"GIT_PROJECT_ROOT=" + filepath.Join(base, "repos"), "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
	}})
	defer server.Close()

	repos := []string{
		`{"type":"vcs","url":` + jsonString(local) + `}`,
		`{"type":"git","url":` + jsonString("file://"+local+"/.git") + `}`,
		`{"type":"git","url":` + jsonString(local) + `,"only-branches":["1.x","feature/*"]}`,
		`{"type":"git","url":` + jsonString(local) + `,"exclude-branches":["v2.*","empty","bad-json"]}`,
		`{"type":"git","url":` + jsonString(local) + `,"only-branches":[]}`,
		// Branches the root requires pass only-branches, matched by their + version, and only for this
		// package; exclude-branches still applies (ed09552b2).
		`{"type":"git","url":` + jsonString(local) + `,"only-branches":[],"x-root-required":{"acme/lib":["1.9999999.9999999.9999999-dev","dev-feature/a+b","dev-release/1.0"],"acme/other":["dev-empty"]}}`,
		`{"type":"git","url":` + jsonString(local) + `,"only-branches":[],"exclude-branches":["release/*"],"x-root-required":{"acme/lib":["dev-release/1.0","dev-broken"]}}`,
		`{"type":"git","url":` + jsonString(local) + `,"exclude-branches":"main"}`,
		`{"type":"git","url":` + jsonString(other) + `}`,
		`{"type":"git","url":` + jsonString(base+"/missing") + `}`,
		`{"type":"vcs","url":` + jsonString(base) + `}`,
		`{"type":"git","url":` + jsonString(server.URL+"/lib.git") + `}`,
		`{"type":"vcs","url":` + jsonString(server.URL+"/lib.git") + `}`,
		`{"type":"git","url":` + jsonString(server.URL+"/missing.git") + `}`,
	}
	compareVCS(t, repos, gitEnv(), func(prefix string) map[string]any {
		return map[string]any{"home": filepath.Join(base, prefix+"home"), "cache-vcs-dir": filepath.Join(base, prefix+"vcs"),
			"cache-repo-dir": filepath.Join(base, prefix+"repo"), "secure-http": false}
	})
}

// compareVCS loads each repository config with Composer and Pico; config gives the Composer config
// for a side, whose paths start with the prefix "php-" or "go-".
func compareVCS(t *testing.T, repos []string, environ []string, config func(prefix string) map[string]any) {
	t.Helper()
	var decoded []any
	for _, repo := range repos {
		decoded = append(decoded, mustRaw(repo))
	}
	var want []vcsResult
	testphp.ComposerEnv(t, vcsScript, environ, map[string]any{"repos": decoded, "config": config("php-")}, &want)
	got := runVCS(t, repos, environ, config("go-"))
	if len(want) != len(repos) {
		t.Fatalf("Composer returned %d results for %d repositories", len(want), len(repos))
	}
	for i := range repos {
		g := strings.NewReplacer("/go-", "/php-", `\\go-`, `\\php-`).Replace(string(mustJSON(t, got[i])))
		w := string(mustJSON(t, want[i]))
		if g != w {
			if dir := os.Getenv("PICO_DUMP_DIFF"); dir != "" {
				_ = os.WriteFile(filepath.Join(dir, "got"+strconv.Itoa(i)+".json"), []byte(g), 0o600)  // #nosec G703 -- debug dump to a developer-chosen dir.
				_ = os.WriteFile(filepath.Join(dir, "want"+strconv.Itoa(i)+".json"), []byte(w), 0o600) // #nosec G703 -- See above.
			}
			t.Errorf("vcs #%d %s differs at byte %d:\n pico     %s\n composer %s", i, repos[i], firstDifference(g, w), around(g, w, g), around(g, w, w))
		}
	}
}

func mustRaw(s string) any {
	v, err := phpjson.DecodeString(s, true)
	if err != nil {
		panic(err)
	}
	return jsonValue(v)
}

// jsonValue turns a decoded PHP value into one encoding/json writes the same way.
func jsonValue(v any) any {
	return rawJSON(phpjson.MustEncode(v, 0))
}

type rawJSON string

func (r rawJSON) MarshalJSON() ([]byte, error) { return []byte(r), nil }

func runVCS(t *testing.T, repos []string, environ []string, settings map[string]any) []vcsResult {
	t.Helper()
	lookup := func(name string) (string, bool) { return gitutil.LookupEnv(environ, name) }
	getenv := func(name string) string {
		v, _ := lookup(name)
		return v
	}
	var results []vcsResult
	for _, repoConfig := range repos {
		io := &quietIO{}
		config := composerconfig.New(func(string) (string, bool) { return "", false }, false, t.TempDir())
		values, err := phpjson.DecodeString(`{"config":`+string(mustJSON(t, settings))+`}`, true)
		if err != nil {
			t.Fatal(err)
		}
		if err := config.Merge(values.(*phpjson.Array), "test"); err != nil {
			t.Fatal(err)
		}
		auth := transport.NewAuth(config, io, nil)
		auth.GitConfig = func(context.Context, string) (string, bool) { return "", false }
		downloadSettings, err := transport.SettingsFrom(config, lookup)
		if err != nil {
			t.Fatal(err)
		}
		downloadSettings.UserAgent = transport.UserAgent(transport.UserAgentInfo{})
		dl, err := transport.New(downloadSettings, auth, io, transport.NewProxies(getenv))
		if err != nil {
			t.Fatal(err)
		}
		env := &vcs.Env{IO: io, Config: config, Downloader: dl, Environ: environ}
		result := vcsResult{Packages: []string{}, EmptyReferences: []string{}}
		decoded := mustDecode(t, repoConfig)
		rootRequired, _ := decoded.Value("x-root-required").(*phpjson.Array)
		decoded.DeleteString("x-root-required")
		repo, err := NewVCS(t.Context(), decoded, env, nil)
		if err == nil {
			if rootRequired != nil {
				repo.RootRequiredBranches = map[string][]string{}
				for _, key := range rootRequired.Keys() {
					branches, _ := rootRequired.Value(key.String()).(*phpjson.Array)
					for _, branch := range branches.Values() {
						repo.RootRequiredBranches[key.String()] = append(repo.RootRequiredBranches[key.String()], phpjson.ToString(branch))
					}
				}
			}
			pkgs, loadErr := repo.Packages()
			if err = loadErr; err == nil {
				result.Packages = dumpAll(pkgs)
				for k, line := range result.Packages {
					result.Packages[k] = trimRight(line)
				}
				result.Name = repo.Name()
				result.EmptyReferences = append(result.EmptyReferences, repo.EmptyReferences...)
				result.BranchError = repo.BranchErrorOccurred
			}
		}
		if err != nil {
			result.Error = err.Error()
		}
		result.Output = io.text()
		results = append(results, result)
	}
	return results
}

func trimRight(s string) string {
	for len(s) > 0 && s[len(s)-1] == ' ' {
		s = s[:len(s)-1]
	}
	return s
}

func firstDifference(a, b string) int {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	return i
}

// around is the part of s near the first difference between a and b.
func around(a, b, s string) string {
	at := firstDifference(a, b)
	return s[max(0, at-80):min(len(s), at+120)]
}
