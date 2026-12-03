package repository

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const githubFunding = `github: [octocat, "surftocat"] # two
patreon: user/name
open_collective: # list
  - foo
  - bar # comment
ko_fi: [
  'a/b',
  c,
]
- stray-after-list
community_bridge: #
  - one
tidelift: npm/lib
- stray-after-entry
custom: ["https://example.com/x", example.org, "not a url", "http:///bad"]
issuehunt: o/r
liberapay: x/
community_bridge: y
liberapay: [
polar: p
- stray-after-open-list
buy_me_a_coffee: b
thanks_dev: u/gh/x
otechie: o
unknown: z
custom: example.COM
`

// serveGitHubRepo registers the API of a repository whose tags and branches cover GitHubDriver's
// pagination, large file, support and funding rules, under the API base of host.
func serveGitHubRepo(h *hostedServer, host, api, owner string) {
	sha := func(c string) string { return strings.Repeat(c, 40) }
	repo := api + "/repos/" + owner + "/lib"
	h.JSON(host, repo, 200, `{"owner":{"login":"`+owner+`"},"name":"lib","default_branch":"main","has_issues":true,"archived":true}`)
	h.JSON(host, repo+"/tags?per_page=100", 200, `[{"name":"v1.0.0","commit":{"sha":"`+sha("1")+`"}},{"name":"1.1.0","commit":{"sha":"`+sha("2")+`"}}]`,
		"Link", `<https://`+host+repo+`/tags?per_page=100&page=2>; rel="next", <https://`+host+repo+`/tags?per_page=100&page=2>; rel="last"`)
	h.JSON(host, repo+"/tags?per_page=100&page=2", 200, `[{"name":"0","commit":{"sha":"`+sha("4")+`"}},{"name":"2.0.0","commit":{"sha":"`+sha("3")+`"}},{"name":"3.0.0","commit":{"sha":"`+sha("5")+`"}}]`)
	h.JSON(host, repo+"/git/refs/heads?per_page=100", 200, `[{"ref":"refs/heads/main","object":{"sha":"`+sha("4")+`"}},`+
		`{"ref":"refs/heads/gh-pages","object":{"sha":"`+sha("6")+`"}},{"ref":"refs/heads/feature","object":{"sha":"`+sha("3")+`"}}]`)
	contents := func(id string) string { return repo + "/contents/composer.json?ref=" + id }
	h.JSON(host, contents(sha("1")), 200, apiContent(`{"name":"acme/lib","support":"x","funding":[{"type":"custom","url":"https://a"}]}`))
	h.JSON(host, contents(sha("3")), 200, `{"encoding":"none","content":"","git_url":"https://`+host+repo+`/git/blobs/`+sha("3")+`"}`)
	h.JSON(host, repo+"/git/blobs/"+sha("3"), 200, apiContent(`{"name":"acme/lib","support":{"issues":"https://i"}}`))
	h.JSON(host, contents(sha("4")), 200, apiContent(`{"name":"acme/lib","abandoned":"other/pkg","extra":{"branch-alias":{"dev-main":"4.x-dev"}}}`))
	h.JSON(host, contents(sha("5")), 200, `{"encoding":"utf-8","content":"{}"}`)
	for _, c := range []string{"1", "3", "4"} {
		h.JSON(host, repo+"/commits/"+sha(c), 200, `{"commit":{"committer":{"date":"2024-02-03T04:05:0`+c+`Z"}}}`)
	}
	h.JSON(host, api+"/repos/"+owner+"/.github/contents/FUNDING.yml", 200, apiContent(githubFunding))
}

// serveSoloRepo registers a repository whose FUNDING.yml lists nothing and whose second branch has
// a large file without a blob URL.
func serveSoloRepo(h *hostedServer) {
	repo := "/repos/solo/app"
	h.JSON("api.github.com", repo, 200, `{"owner":{"login":"solo"},"name":"app","master_branch":"trunk","private":true}`)
	h.JSON("api.github.com", repo+"/tags?per_page=100", 200, `[]`)
	h.JSON("api.github.com", repo+"/git/refs/heads?per_page=100", 200, `[{"ref":"refs/heads/trunk","object":{"sha":"`+strings.Repeat("7", 40)+`"}},`+
		`{"ref":"refs/heads/big","object":{"sha":"`+strings.Repeat("8", 40)+`"}}]`)
	h.JSON("api.github.com", repo+"/contents/composer.json?ref="+strings.Repeat("7", 40), 200, apiContent(`{"name":"solo/app","time":"2020-01-01"}`))
	h.JSON("api.github.com", repo+"/contents/composer.json?ref="+strings.Repeat("8", 40), 200, `{"encoding":"none","content":""}`)
	h.JSON("api.github.com", repo+"/contents/.github/FUNDING.yml", 200, apiContent("# nothing here\n"))
}

// serveZeroFundingRepo registers a repository whose FUNDING.yml decodes to "0", which ends the funding
// lookup before the owner's FUNDING.yml, as Composer 2.11.3 does.
func serveZeroFundingRepo(h *hostedServer) {
	repo := "/repos/zero/app"
	sha := strings.Repeat("9", 40)
	h.JSON("api.github.com", repo, 200, `{"owner":{"login":"zero"},"name":"app","default_branch":"main"}`)
	h.JSON("api.github.com", repo+"/tags?per_page=100", 200, `[]`)
	h.JSON("api.github.com", repo+"/git/refs/heads?per_page=100", 200, `[{"ref":"refs/heads/main","object":{"sha":"`+sha+`"}}]`)
	h.JSON("api.github.com", repo+"/contents/composer.json?ref="+sha, 200, apiContent(`{"name":"zero/app"}`))
	h.JSON("api.github.com", repo+"/commits/"+sha, 200, `{"commit":{"committer":{"date":"2024-02-03T04:05:00Z"}}}`)
	h.JSON("api.github.com", repo+"/contents/.github/FUNDING.yml", 200, apiContent("0"))
	h.JSON("api.github.com", "/repos/zero/.github/contents/FUNDING.yml", 200, apiContent(githubFunding))
}

func TestGitHubDriverMatchesComposer(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := newHostedServer(t, "github.com", "api.github.com", "www.github.com", "ghe.example")
	serveGitHubRepo(h, "api.github.com", "", "acme")
	serveGitHubRepo(h, "ghe.example", "/api/v3", "corp")
	serveSoloRepo(h)
	serveZeroFundingRepo(h)
	h.JSON("api.github.com", "/repos/acme/limited", 403, `{"message":"API rate limit exceeded"}`,
		"X-RateLimit-Remaining", "0", "X-RateLimit-Limit", "60", "X-RateLimit-Reset", "1700000000")

	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o750); err != nil {
		t.Fatal(err)
	}
	gitIn(t, work, "init", "-q", "-b", "main")
	commit(t, work, `{"name":"acme/cloned"}`, "one")
	gitIn(t, work, "tag", "1.0.0")
	gitIn(t, work, "clone", "-q", "--bare", work, filepath.Join(base, "git", "acme", "lib.git"))
	gitIn(t, work, "clone", "-q", "--bare", work, filepath.Join(base, "ssh", "acme", "private.git"))
	h.Handle("github.com", gitBackend(git, filepath.Join(base, "git")))

	repos := []string{
		`{"type":"vcs","url":"https://github.com/acme/lib"}`,
		`{"type":"github","url":"git@github.com:acme/lib.git"}`,
		`{"type":"vcs","url":"https://www.github.com/acme/lib/"}`,
		`{"type":"vcs","url":"https://ghe.example/corp/lib.git"}`,
		`{"type":"github","url":"https://github.com/acme/missing","allow-git-fallback":false}`,
		`{"type":"github","url":"https://github.com/acme/limited","allow-git-fallback":false}`,
		`{"type":"github","url":"https://github.com/acme/lib.git","no-api":true}`,
		`{"type":"github","url":"https://github.com/acme"}`,
		`{"type":"github","url":"https://github.com/acme/private"}`,
		`{"type":"github","url":"https://github.com/acme/ghost"}`,
		`{"type":"vcs","url":"https://github.com/solo/app"}`,
		`{"type":"vcs","url":"https://github.com/zero/app"}`,
		`{"type":"vcs","url":"git@other.example:acme/lib.git"}`,
	}
	environ := append(h.Environ(gitEnv()), "GIT_SSH_COMMAND="+fakeSSH(t, filepath.Join(base, "ssh")))
	compareVCS(t, repos, environ, func(prefix string) map[string]any {
		return map[string]any{"home": filepath.Join(base, prefix+"home"), "cache-vcs-dir": filepath.Join(base, prefix+"vcs"),
			"cache-repo-dir": filepath.Join(base, prefix+"repo"), "cafile": h.CAFile, "github-domains": []string{"github.com", "ghe.example"}}
	})
	// Without the API, the driver clones over the protocols github-protocols allows: acme/private only
	// over ssh, and acme/lib not at all, since the fake ssh host doesn't serve it.
	noAPI := []string{`{"type":"vcs","url":"https://github.com/acme/private"}`, `{"type":"vcs","url":"https://github.com/acme/lib"}`}
	compareVCS(t, noAPI, environ, func(prefix string) map[string]any {
		return map[string]any{"home": filepath.Join(base, prefix+"noapi-home"), "cache-vcs-dir": filepath.Join(base, prefix+"noapi-vcs"),
			"cache-repo-dir": filepath.Join(base, prefix+"noapi-repo"), "cafile": h.CAFile, "use-github-api": false, "github-protocols": []string{"ssh"}}
	})
}
