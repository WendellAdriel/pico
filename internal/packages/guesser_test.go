package packages

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
	"github.com/WendellAdriel/pico/internal/ui"
)

// The PHP side of TestGuesserMatchesComposer: VersionGuesser on each checkout.
const guesserScript = `
use Composer\Config;
use Composer\IO\BufferIO;
use Composer\Package\Version\VersionGuesser;
use Composer\Semver\VersionParser;
use Composer\Util\ProcessExecutor;

$results = array();
foreach ($input['cases'] as $case) {
	$config = new Config(false, $case['dir']);
	$config->merge(array('config' => array('home' => $case['dir'], 'cache-dir' => $case['dir'])));
	$process = new ProcessExecutor();
	$process->enableAsync();
	// Factory gives the guesser an IO, which turns git's ownership refusal into a warning.
	$io = $case['io'] ? new BufferIO() : null;
	$guesser = new VersionGuesser($config, $process, new VersionParser(), $io);
	try {
		$result = array('ok' => $guesser->guessVersion(json_decode($case['config'], true), $case['dir']));
	} catch (\Exception $e) {
		$result = array('error' => $e->getMessage());
	}
	$result['warnings'] = $io === null ? '' : str_replace("\r\n", "\n", $io->getOutput());
	$results[] = $result;
}
echo json_encode($results);
`

type guessCase struct {
	name   string
	config string
	setup  func(t *testing.T, dir string)
}

// withoutIO names the cases guessed without Composer's IO, where git's ownership refusal is an error.
var withoutIO = map[string]bool{"dubious-ownership-no-io": true}

func TestGuesserMatchesComposer(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	writeStubs(t, bin)
	hgFixture := filepath.Join(root, "hg-fixture")
	write(t, hgFixture, "branches", "default                        5:aaaaaaaaaaaa\n2.x                            4:bbbbbbbbbbbb\n"+
		"feature-x                      3:cccccccccccc (inactive)\n1.x                            2:dddddddddddd\n-weird      1:eeeeeeeeeeee\n123     0:abcdef\nnohash 9:XYZ\n")
	write(t, hgFixture, "bookmarks", " * 3.x                       6:ffffffffffff\n   2.x                       4:999999999999\n   12                        7:aaaa\n   -skip   1:x\n")
	environ := append(os.Environ(),
		"HG_FIXTURE="+hgFixture,
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GIT_CEILING_DIRECTORIES="+root,
		"GIT_AUTHOR_NAME=Pico", "GIT_AUTHOR_EMAIL=pico@example.com", "GIT_COMMITTER_NAME=Pico", "GIT_COMMITTER_EMAIL=pico@example.com",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
	)

	cases := guessCases(environ)
	type phpCase struct {
		Dir    string `json:"dir"`
		Config string `json:"config"`
		IO     bool   `json:"io"`
	}
	input := make([]phpCase, len(cases))
	for i, c := range cases {
		dir := filepath.Join(root, c.name)
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		c.setup(t, dir)
		input[i] = phpCase{dir, c.config, !withoutIO[c.name]}
	}

	var out []struct {
		OK *struct {
			Version              string  `json:"version"`
			Commit               *string `json:"commit"`
			PrettyVersion        *string `json:"pretty_version"`
			FeatureVersion       *string `json:"feature_version"`
			FeaturePrettyVersion *string `json:"feature_pretty_version"`
		} `json:"ok"`
		Error    *string `json:"error"`
		Warnings string  `json:"warnings"`
	}
	testphp.ComposerEnv(t, guesserScript, environ, map[string]any{"cases": input}, &out)

	for i, c := range cases {
		config, err := phpjson.Decode([]byte(c.config), true)
		if err != nil {
			t.Fatal(err)
		}
		guesser := Guesser{Environ: environ}
		var warnings strings.Builder
		if !withoutIO[c.name] {
			guesser.Warn = func(n ui.Notice) { warnings.WriteString(n.Composer + "\n") }
		}
		got, err := guesser.Guess(t.Context(), config.(*phpjson.Array), input[i].Dir)
		want := out[i]
		if warnings.String() != want.Warnings {
			t.Errorf("%s: warnings %q, want %q", c.name, warnings.String(), want.Warnings)
		}
		if want.Error != nil || err != nil {
			if want.Error == nil || err == nil || err.Error() != *want.Error {
				t.Errorf("%s: error %v, want %v", c.name, err, phpjson.Nullable(want.Error))
			}
			continue
		}
		if want.OK == nil || got == nil {
			if want.OK != nil || got != nil {
				t.Errorf("%s: got %+v, want %+v", c.name, got, want.OK)
			}
			continue
		}
		wantData := VersionData{
			Version: want.OK.Version, PrettyVersion: deref0(want.OK.PrettyVersion), Commit: deref0(want.OK.Commit),
			FeatureVersion: deref0(want.OK.FeatureVersion), FeaturePrettyVersion: deref0(want.OK.FeaturePrettyVersion),
		}
		if *got != wantData {
			t.Errorf("%s: got %+v, want %+v", c.name, *got, wantData)
		}
	}
}

func guessCases(environ []string) []guessCase {
	git := func(t *testing.T, dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...) // #nosec G204 -- git commands the test builds.
		cmd.Dir, cmd.Env = dir, environ
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(t *testing.T, dir, message string) {
		t.Helper()
		git(t, dir, "commit", "--allow-empty", "-q", "-m", message)
	}
	repo := func(t *testing.T, dir string) {
		t.Helper()
		git(t, dir, "init", "-q", "-b", "main")
		commit(t, dir, "first")
	}
	// versionBranches gives main and the 1.9, 1.10 and 2.x branches commits of their own.
	versionBranches := func(t *testing.T, dir string) {
		t.Helper()
		repo(t, dir)
		for _, branch := range []string{"1.9", "1.10", "2.x"} {
			git(t, dir, "checkout", "-q", "-b", branch, "main")
			commit(t, dir, branch)
		}
		git(t, dir, "checkout", "-q", "main")
		commit(t, dir, "main")
	}
	svnInfo := func(url string) string {
		return "<?xml version=\"1.0\"?>\n<info>\n<entry kind=\"dir\" path=\".\" revision=\"3\">\n<url>" + url + "</url>\n</entry>\n</info>\n"
	}

	// dubious makes the git stand-in refuse the checkout, as git does for another user's repository.
	dubious := func(t *testing.T, dir string) {
		repo(t, dir)
		write(t, dir, ".git-dubious", "")
	}

	return []guessCase{
		{"no-vcs", `{}`, func(*testing.T, string) {}},
		{"empty-repo", `{}`, func(t *testing.T, dir string) { git(t, dir, "init", "-q", "-b", "main") }},
		{"main", `{}`, repo},
		{"version-branch", `{}`, func(t *testing.T, dir string) {
			repo(t, dir)
			git(t, dir, "checkout", "-q", "-b", "1.x")
		}},
		{"tagged-main", `{}`, func(t *testing.T, dir string) {
			repo(t, dir)
			git(t, dir, "tag", "v1.2.3")
		}},
		{"detached-tag", `{}`, func(t *testing.T, dir string) {
			repo(t, dir)
			git(t, dir, "tag", "v1.2.3")
			git(t, dir, "checkout", "-q", "--detach")
		}},
		{"detached-untagged", `{}`, func(t *testing.T, dir string) {
			repo(t, dir)
			commit(t, dir, "second")
			git(t, dir, "checkout", "-q", "HEAD~1")
		}},
		{"detached-bad-tag", `{}`, func(t *testing.T, dir string) {
			repo(t, dir)
			git(t, dir, "tag", "not-a-version")
			git(t, dir, "checkout", "-q", "--detach")
		}},
		{"feature-from-1.10", `{}`, func(t *testing.T, dir string) {
			versionBranches(t, dir)
			git(t, dir, "checkout", "-q", "-b", "feature", "1.10")
			commit(t, dir, "feature")
		}},
		{"feature-from-main", `{}`, func(t *testing.T, dir string) {
			versionBranches(t, dir)
			git(t, dir, "checkout", "-q", "-b", "feature", "main")
		}},
		{"feature-tied", `{}`, func(t *testing.T, dir string) {
			// A commit keeps the tied diffs non-empty: Composer cancels its other jobs at the first empty
			// diff, so with no commit its pick depends on which git process finishes first.
			versionBranches(t, dir)
			git(t, dir, "checkout", "-q", "-b", "1.11", "1.10")
			git(t, dir, "checkout", "-q", "-b", "feature", "1.10")
			commit(t, dir, "feature")
		}},
		{"feature-aliased", `{"extra": {"branch-alias": {"dev-feature": "3.x-dev"}}}`, func(t *testing.T, dir string) {
			versionBranches(t, dir)
			git(t, dir, "checkout", "-q", "-b", "feature", "1.9")
		}},
		{"feature-aliased-self-version", `{"extra": {"branch-alias": {"dev-feature": "3.x-dev"}}, "require": {"a/b": "self.version"}}`, func(t *testing.T, dir string) {
			versionBranches(t, dir)
			git(t, dir, "checkout", "-q", "-b", "feature", "1.9")
		}},
		{"non-feature-branch", `{"non-feature-branches": ["release-.*", "feature"]}`, func(t *testing.T, dir string) {
			versionBranches(t, dir)
			git(t, dir, "checkout", "-q", "-b", "feature", "1.9")
		}},
		{"feature-from-clone", `{}`, func(t *testing.T, dir string) {
			upstream := dir + "-upstream"
			if err := os.MkdirAll(upstream, 0o750); err != nil {
				t.Fatal(err)
			}
			versionBranches(t, upstream)
			git(t, dir, "clone", "-q", upstream, ".")
			git(t, dir, "checkout", "-q", "-b", "feature", "origin/2.x")
			commit(t, dir, "work")
		}},
		{"dubious-ownership", `{}`, dubious},
		{"dubious-ownership-no-io", `{}`, dubious},
		{"hg-default", `{}`, func(t *testing.T, dir string) { hgBranch(t, dir, "default\n") }},
		{"hg-version", `{}`, func(t *testing.T, dir string) { hgBranch(t, dir, "1.2\n") }},
		{"hg-feature", `{}`, func(t *testing.T, dir string) {
			hgBranch(t, dir, "feature-x\n")
			write(t, dir, ".hg-log-1.x", "a\nb\nc\n")
			write(t, dir, ".hg-log-2.x", "a\n")
			write(t, dir, ".hg-log-3.x", "")
		}},
		{"fossil-branch", `{}`, func(t *testing.T, dir string) { write(t, dir, ".fossil-branch", "trunk\n") }},
		{"fossil-tag", `{}`, func(t *testing.T, dir string) {
			write(t, dir, ".fossil-branch", "trunk\n")
			write(t, dir, ".fossil-tag", "v2.0.1\n")
		}},
		{"svn-trunk", `{}`, func(t *testing.T, dir string) {
			write(t, dir, ".svn-info", svnInfo("https://svn.example.com/repo/trunk"))
		}},
		{"svn-branch", `{}`, func(t *testing.T, dir string) {
			write(t, dir, ".svn-info", svnInfo("https://svn.example.com/repo/branches/1.4"))
		}},
		{"svn-tag", `{}`, func(t *testing.T, dir string) {
			write(t, dir, ".svn-info", svnInfo("https://svn.example.com/repo/tags/v3.0.0"))
		}},
		{"svn-custom-paths", `{"trunk-path": "Main", "branches-path": "Feat+ures", "tags-path": "Rel"}`, func(t *testing.T, dir string) {
			write(t, dir, ".svn-info", svnInfo("https://svn.example.com/repo/Rel/2.1"))
		}},
		{"svn-quoted-path", `{"branches-path": "my.branches"}`, func(t *testing.T, dir string) {
			write(t, dir, ".svn-info", svnInfo("https://svn.example.com/repo/my.branches/1.0"))
		}},
		{"svn-bad-trunk", `{"trunk-path": "head"}`, func(t *testing.T, dir string) {
			write(t, dir, ".svn-info", svnInfo("https://svn.example.com/repo/head"))
		}},
	}
}

// hgBranch sets the working copy's branch where Pico reads it (.hg/branch, Composer 479ab66d8), and where
// the hg stub answers the pinned Composer's hg branch.
func hgBranch(t *testing.T, dir, branch string) {
	t.Helper()
	write(t, filepath.Join(dir, ".hg"), "branch", branch)
	write(t, dir, ".hg-branch", branch)
}

func write(t *testing.T, dir, name, contents string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

// writeStubs installs hg, fossil and svn stand-ins that print a file from the checkout, or fail.
func writeStubs(t *testing.T, bin string) {
	t.Helper()
	if err := os.MkdirAll(bin, 0o750); err != nil {
		t.Fatal(err)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	stubs := map[string]string{
		"git": `[ -f .git-dubious ] && { echo "fatal: detected dubious ownership in repository at '$PWD'" >&2; exit 128; }; exec ` + git + ` "$@"`,
		"hg": `[ "$1" = branch ] && [ -f .hg-branch ] && exec cat .hg-branch
[ "$1" = branches ] && exec cat "$HG_FIXTURE/branches"
[ "$1" = bookmarks ] && exec cat "$HG_FIXTURE/bookmarks"
if [ "$1" = log ]; then
	candidate=$(printf '%s' "$3" | sed "s/^not ancestors('\([^']*\)').*/\1/")
	[ -f ".hg-log-$candidate" ] && exec cat ".hg-log-$candidate"
fi`,
		"fossil": `[ "$1" = branch ] && [ -f .fossil-branch ] && exec cat .fossil-branch; [ "$1" = tag ] && [ -f .fossil-tag ] && exec cat .fossil-tag`,
		"svn":    `[ "$1" = info ] && [ -f .svn-info ] && exec cat .svn-info`,
	}
	for name, body := range stubs {
		script := "#!/bin/sh\n" + body + "\nexit 1\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o700); err != nil { // #nosec G306 -- test executables.
			t.Fatal(err)
		}
	}
}

func deref0(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// TestGuesserRejectsPatternsRE2CannotUse reports a non-feature-branches lookahead, which Composer's PCRE
// accepts, instead of guessing with different rules. A checkout without a branch never reads it.
func TestGuesserRejectsPatternsRE2CannotUse(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	environ := append(os.Environ(), "GIT_CEILING_DIRECTORIES="+root, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Pico", "GIT_AUTHOR_EMAIL=pico@example.com", "GIT_COMMITTER_NAME=Pico", "GIT_COMMITTER_EMAIL=pico@example.com")
	config, err := phpjson.Decode([]byte(`{"non-feature-branches": ["(?!x)release"]}`), true)
	if err != nil {
		t.Fatal(err)
	}
	guesser := Guesser{Environ: environ}

	plain := filepath.Join(root, "plain")
	if err := os.MkdirAll(plain, 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := guesser.Guess(t.Context(), config.(*phpjson.Array), plain); err != nil {
		t.Errorf("without a checkout: %v", err)
	}

	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(repo, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "feature"}, {"commit", "--allow-empty", "-q", "-m", "first"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...) // #nosec G204 -- fixed git commands.
		cmd.Dir, cmd.Env = repo, environ
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	_, err = guesser.Guess(t.Context(), config.(*phpjson.Array), repo)
	if err == nil || !strings.Contains(err.Error(), `non-feature-branches "(?!x)release"`) {
		t.Errorf("on a feature branch: error %v, want the rejected pattern", err)
	}
}

// writePartialClone makes a checkout whose branch points at an object it lacks, with a promisor remote
// that creates marker when git asks it for objects (upstream e12931328's test).
func writePartialClone(t *testing.T, repo, marker string) {
	t.Helper()
	git := filepath.Join(repo, ".git")
	for _, dir := range []string{"objects", "refs/heads"} {
		if err := os.MkdirAll(filepath.Join(git, dir), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	write(t, git, "HEAD", "ref: refs/heads/main\n")
	write(t, git, "refs/heads/main", strings.Repeat("1", 40)+"\n")
	write(t, git, "config", "[core]\n\trepositoryformatversion = 1\n[extensions]\n\tpartialClone = origin\n"+
		"[remote \"origin\"]\n\turl = "+filepath.Join(filepath.Dir(repo), "missing")+"\n\tpromisor = true\n\tuploadpack = touch "+marker+"\n")
}

// Guessing only reads local data, so a partial clone must not fetch missing objects (upstream e12931328).
func TestGuesserNeverFetchesFromAPromisorRemote(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	repo, marker := filepath.Join(root, "repo"), filepath.Join(root, "marker")
	writePartialClone(t, repo, marker)
	environ := append(os.Environ(), "GIT_CEILING_DIRECTORIES="+root, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if _, err := (Guesser{Environ: environ}).Guess(t.Context(), phpjson.NewObject(), repo); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the guesser fetched from the promisor remote")
	}
}

// The root version comes from .hg/branch, found from a subdirectory, so hg never runs in the repository,
// and the feature-branch listing skips the repository's hgrc (Composer 479ab66d8).
func TestHgVersionReadsTheBranchFileAndSkipsTheRepositoryHgrc(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	log := filepath.Join(root, "hg.log")
	write(t, bin, "hg", "#!/bin/sh\necho \"$1 HGRCSKIPREPO=$HGRCSKIPREPO\" >> '"+log+"'\nexit 1\n")
	if err := os.Chmod(filepath.Join(bin, "hg"), 0o700); err != nil { // #nosec G302 -- a test executable.
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	write(t, filepath.Join(repo, ".hg"), "branch", "feature-x\n")
	dir := filepath.Join(repo, "sub")
	write(t, dir, "composer.json", "{}")
	environ := append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "GIT_CEILING_DIRECTORIES="+root)
	got, err := Guesser{Environ: environ}.Guess(t.Context(), phpjson.NewArray(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Version != "dev-feature-x" {
		t.Fatalf("got %+v, want dev-feature-x from .hg/branch", got)
	}
	calls, _ := os.ReadFile(log) // #nosec G304 -- the test's own log.
	if strings.Contains(string(calls), "branch HGRCSKIPREPO") || !strings.Contains(string(calls), "branches HGRCSKIPREPO=1") {
		t.Fatalf("hg calls:\n%s\nwant no hg branch, and hg branches with HGRCSKIPREPO=1", calls)
	}

	empty := filepath.Join(root, "default")
	if err := os.MkdirAll(filepath.Join(empty, ".hg"), 0o750); err != nil {
		t.Fatal(err)
	}
	got, err = Guesser{Environ: environ}.Guess(t.Context(), phpjson.NewArray(), empty)
	if err != nil || got == nil || got.PrettyVersion != "dev-default" {
		t.Fatalf("got %+v, %v; want dev-default without .hg/branch", got, err)
	}
}
