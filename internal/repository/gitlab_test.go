package repository

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// serveGitLabProject registers a project whose refs cover GitLabDriver's pagination, raw file and
// support rules.
func serveGitLabProject(h *hostedServer) {
	sha := func(c string) string { return strings.Repeat(c, 40) }
	api := "/api/v4/projects/acme%2Flib"
	h.JSON("gitlab.com", api, 200, `{"id":1,"default_branch":"main","web_url":"https://gitlab.com/acme/lib","issues_enabled":true,"archived":true,`+
		`"visibility":"public","http_url_to_repo":"https://gitlab.com/acme/lib.git","ssh_url_to_repo":"git@gitlab.com:acme/lib.git"}`)
	var tags []string
	for i := range 100 {
		tags = append(tags, `{"name":"v1.0.`+strconv.Itoa(i)+`","commit":{"id":"`+sha("1")+`","committed_date":"2024-01-02T03:04:05.000Z"}}`)
	}
	h.JSON("gitlab.com", api+"/repository/tags?per_page=100", 200, "["+strings.Join(tags, ",")+"]",
		"Link", `<https://gitlab.com`+api+`/repository/tags?per_page=100&page=2>; rel="next"`)
	h.JSON("gitlab.com", api+"/repository/tags?per_page=100&page=2", 200, `[{"name":"0","commit":{"id":"`+sha("4")+`","committed_date":"2024-03-04T05:06:07Z"}},{"name":"2.0.0","commit":{"id":"`+sha("2")+`","committed_date":"2024-01-01T00:00:00Z"}}]`,
		"Link", `<https://gitlab.com`+api+`/repository/tags?per_page=100&page=3>; rel="next"`)
	h.JSON("gitlab.com", api+"/repository/branches?per_page=100", 200, `[{"name":"main","commit":{"id":"`+sha("3")+`","committed_date":"2024-03-04T05:06:07.000+02:00"}},`+
		`{"name":"feature/x","commit":{"id":"`+sha("2")+`","committed_date":"2024-01-01T00:00:00Z"}}]`)
	raw := func(id string) string { return api + "/repository/files/composer%2Ejson/raw?ref=" + id }
	h.JSON("gitlab.com", raw(sha("1")), 200, `{"name":"acme/lib","support":"str"}`)
	h.JSON("gitlab.com", raw(sha("3")), 200, `{"name":"acme/lib","support":{"source":"s","issues":"i"}}`)
	h.JSON("gitlab.com", raw(sha("4")), 200, `{"name":"acme/lib"}`)
	h.JSON("gitlab.com", raw("main"), 200, `{"name":"acme/stale"}`)
	h.JSON("gitlab.com", "/api/v4/projects/acme%2Fanon", 200, `{"id":5,"visibility":"public"}`)
	h.JSON("gitlab.com", "/api/v4/projects/acme%2Fdisabled", 200, `{"id":6,"repository_access_level":"disabled"}`)
	ported := "/api/v4/projects/team%2Fapp"
	h.JSON("gl2.example", ported, 200, `{"id":8,"default_branch":"main","visibility":"private","web_url":"https://gl2.example:8443/team/app",`+
		`"ssh_url_to_repo":"ssh://git@gl2.example:2222/team/app.git"}`)
	h.JSON("gl2.example", ported+"/repository/tags?per_page=100", 200, `[]`)
	h.JSON("gl2.example", ported+"/repository/branches?per_page=100", 200, `[{"name":"main","commit":{"id":"`+sha("9")+`","committed_date":"2024-01-01T00:00:00Z"}}]`)
	h.JSON("gl2.example", ported+"/repository/files/composer%2Ejson/raw?ref="+sha("9"), 200, `{"name":"team/app"}`)
	h.JSON("gl.example", "/gitlab/api/v4/projects/team%2Fsub%2Fapp", 200, `{"id":7,"visibility":"private","permissions":{"project_access":{"access_level":10},"group_access":null}}`)
}

func TestGitLabDriverMatchesComposer(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := newHostedServer(t, "gitlab.com", "gl.example:8443", "gl2.example:8443")
	serveGitLabProject(h)
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o750); err != nil {
		t.Fatal(err)
	}
	gitIn(t, work, "init", "-q", "-b", "trunk")
	commit(t, work, `{"name":"acme/anon"}`, "one")
	gitIn(t, work, "clone", "-q", "--bare", work, filepath.Join(base, "git", "acme", "anon.git"))
	gitIn(t, work, "clone", "-q", "--bare", work, filepath.Join(base, "ssh", "acme", "private.git"))
	h.Handle("gitlab.com", gitBackend(git, filepath.Join(base, "git")))

	repos := []string{
		`{"type":"vcs","url":"https://gitlab.com/acme/lib"}`,
		`{"type":"gitlab","url":"git@gitlab.com:acme/lib.git"}`,
		`{"type":"vcs","url":"https://gl.example:8443/gitlab/team/sub/app.git"}`,
		`{"type":"gitlab","url":"https://gl.example:8443/gitlab/team/sub/app.git","allow-git-fallback":false}`,
		`{"type":"gitlab","url":"https://gitlab.com/acme/private"}`,
		`{"type":"gitlab","url":"https://gitlab.com/acme/ghost"}`,
		`{"type":"gitlab","url":"https://gitlab.com/acme/anon"}`,
		`{"type":"gitlab","url":"https://gitlab.com/acme/disabled"}`,
		`{"type":"gitlab","url":"https://other.example/acme/lib"}`,
		`{"type":"gitlab","url":"git@gitlab.com:acme/lib.git","secure-http":false}`,
		`{"type":"gitlab","url":"https://gitlab.com/acme/lib.git/"}`,
		`{"type":"vcs","url":"https://gl2.example:8443/team/app"}`,
		`{"type":"gitlab","url":"https://gitlab.com/"}`,
	}
	environ := append(h.Environ(gitEnv()), "GIT_SSH_COMMAND="+fakeSSH(t, filepath.Join(base, "ssh")))
	config := func(extra map[string]any) func(string) map[string]any {
		return func(prefix string) map[string]any {
			c := map[string]any{"home": filepath.Join(base, prefix+"home"), "cache-vcs-dir": filepath.Join(base, prefix+"vcs"),
				"cache-repo-dir": filepath.Join(base, prefix+"repo"), "cafile": h.CAFile, "gitlab-domains": []string{"gitlab.com", "gl.example/gitlab", "gl2.example"}}
			for k, v := range extra {
				c[k] = v
			}
			return c
		}
	}
	compareVCS(t, repos, environ, config(nil))
	compareVCS(t, repos[:1], environ, config(map[string]any{"gitlab-protocol": "git"}))
	compareVCS(t, repos[:1], environ, config(map[string]any{"gitlab-protocol": "ftp"}))
}
