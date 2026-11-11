package repository

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// serveForgejoRepos registers repositories covering ForgejoDriver's pagination, contents, support
// and fallback rules.
func serveForgejoRepos(h *hostedServer) {
	sha := func(c string) string { return strings.Repeat(c, 40) }
	repo := "/api/v1/repos/acme/lib"
	h.JSON("codeberg.org", repo, 200, `{"html_url":"https://codeberg.org/acme/lib","clone_url":"https://codeberg.org/acme/lib.git",`+
		`"ssh_url":"git@codeberg.org:acme/lib.git","private":false,"default_branch":"main","has_issues":true,"archived":true}`)
	h.JSON("codeberg.org", repo+"/tags?per_page=100", 200, `[{"name":"1.0.0","commit":{"sha":"`+sha("1")+`"}},{"name":"0","commit":{"sha":"`+sha("4")+`"}}]`,
		"Link", `<https://codeberg.org`+repo+`/tags?per_page=100&page=2>; rel="next"`)
	h.JSON("codeberg.org", repo+"/tags?per_page=100&page=2", 200, `[{"name":"2.0.0","commit":{"sha":"`+sha("2")+`"}},{"name":"3.0.0","commit":{"sha":"`+sha("6")+`"}},`+
		`{"name":"4.0.0","commit":{"sha":"`+sha("9")+`"}},{"name":"5.0.0","commit":{"sha":"`+sha("7")+`"}}]`)
	h.JSON("codeberg.org", repo+"/branches?per_page=100", 200, `[{"name":"main","commit":{"id":"`+sha("3")+`"}},{"name":"feature","commit":{"id":"`+sha("5")+`"}},`+
		`{"name":"hotfix","commit":{"id":"`+sha("7")+`"}}]`)
	contents := func(ref string) string { return repo + "/contents/composer.json?ref=" + ref }
	h.JSON("codeberg.org", contents(sha("1")), 200, apiContent(`{"name":"acme/lib","support":"x"}`))
	large := `{"encoding":"none","content":"","git_url":"https://codeberg.org` + repo + `/git/blobs/` + sha("3") + `"}`
	h.JSON("codeberg.org", contents(sha("3")), 200, large)
	h.JSON("codeberg.org", contents("main"), 200, large)
	h.JSON("codeberg.org", repo+"/git/blobs/"+sha("3"), 200, apiContent(`{"name":"acme/lib","support":{"issues":"i"},"abandoned":"x/y"}`))
	h.JSON("codeberg.org", contents(sha("4")), 200, `{}`)
	h.JSON("codeberg.org", contents(sha("5")), 200, `{"encoding":"base64","content":"!!notbase64"}`)
	h.JSON("codeberg.org", contents(sha("6")), 200, apiContent(`{"name":"acme/lib","time":"2020-01-01","support":{"source":"s"}}`))
	h.JSON("codeberg.org", contents(sha("9")), 200, `{"encoding":"none","content":""}`)
	h.JSON("codeberg.org", contents(sha("7")), 200, apiContent(`{"name":"acme/lib"}`))
	for _, c := range []string{"1", "3", "7"} {
		h.JSON("codeberg.org", repo+"/git/commits/"+sha(c)+"?verification=false&files=false", 200, `{"commit":{"committer":{"date":"2024-05-0`+c+`T00:00:00Z"}}}`)
	}

	hidden := "/api/v1/repos/acme/secret"
	h.JSON("codeberg.org", hidden, 200, `{"html_url":"https://codeberg.org/acme/secret","clone_url":"https://codeberg.org/acme/secret.git",`+
		`"ssh_url":"git@codeberg.org:acme/secret.git","private":true,"default_branch":"trunk","has_issues":false,"archived":false}`)
	h.JSON("codeberg.org", hidden+"/tags?per_page=100", 200, `null`, "Link", `<https://codeberg.org`+hidden+`/tags?page=2>; rel="next"`)
	h.JSON("codeberg.org", hidden+"/tags?page=2", 200, `[{"name":"9.0.0","commit":{"sha":"`+sha("8")+`"}}]`)
	h.JSON("codeberg.org", hidden+"/branches?per_page=100", 200, `[{"name":"trunk","commit":{"id":"`+sha("8")+`"}}]`)
	h.JSON("codeberg.org", hidden+"/contents/composer.json?ref=trunk", 200, apiContent(`{"name":"acme/secret","time":"2020-01-01"}`))
	h.JSON("codeberg.org", hidden+"/contents/composer.json?ref="+sha("8"), 200, apiContent(`{"name":"acme/secret","time":"2020-01-01"}`))
	h.JSON("codeberg.org", "/api/v1/repos/acme/limited", 429, `{"message":"rate limited"}`)
}

func TestForgejoDriverMatchesComposer(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := newHostedServer(t, "codeberg.org", "forge.example")
	serveForgejoRepos(h)
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o750); err != nil {
		t.Fatal(err)
	}
	gitIn(t, work, "init", "-q", "-b", "trunk")
	commit(t, work, `{"name":"acme/gone"}`, "one")
	gitIn(t, work, "clone", "-q", "--bare", work, filepath.Join(base, "ssh", "acme", "gone.git"))

	repos := []string{
		`{"type":"vcs","url":"https://codeberg.org/acme/lib"}`,
		`{"type":"vcs","url":"git@codeberg.org:acme/lib.git"}`,
		`{"type":"vcs","url":"https://CodeBerg.org/acme/secret/"}`,
		`{"type":"vcs","url":"https://codeberg.org/acme/gone.git"}`,
		`{"type":"vcs","url":"https://codeberg.org/acme/ghost"}`,
		`{"type":"vcs","url":"https://codeberg.org/acme/limited","allow-git-fallback":false}`,
		`{"type":"vcs","url":"https://forge.example/acme/lib","allow-git-fallback":false}`,
		`{"type":"vcs","url":"https://other.example/acme/lib"}`,
	}
	environ := append(h.Environ(gitEnv()), "GIT_SSH_COMMAND="+fakeSSH(t, filepath.Join(base, "ssh")))
	compareVCS(t, repos, environ, func(prefix string) map[string]any {
		return map[string]any{"home": filepath.Join(base, prefix+"home"), "cache-vcs-dir": filepath.Join(base, prefix+"vcs"),
			"cache-repo-dir": filepath.Join(base, prefix+"repo"), "cafile": h.CAFile, "forgejo-domains": []string{"codeberg.org", "forge.example"}}
	})
}
