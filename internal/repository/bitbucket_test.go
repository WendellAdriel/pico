package repository

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// serveBitbucketRepos registers repositories covering GitBitbucketDriver's pagination, branch
// lookup, support and homepage rules.
func serveBitbucketRepos(h *hostedServer) {
	sha := func(c string) string { return strings.Repeat(c, 40) }
	const api = "/2.0/repositories/"
	repoData := func(name, scm, extra string) string {
		base := "https://api.bitbucket.org" + api + "acme/" + name
		return `{"scm":"` + scm + `",` + extra + `"links":{"clone":[{"name":"https","href":"https://user@bitbucket.org/acme/` + name + `.git"},` +
			`{"name":"ssh","href":"git@bitbucket.org:acme/` + name + `.git"}],"branches":{"href":"` + base + `/refs/branches"},` +
			`"tags":{"href":"` + base + `/refs/tags"},"html":{"href":"https://bitbucket.org/acme/` + name + `"}}}`
	}
	tagQuery := "?pagelen=100&fields=values.name%2Cvalues.target.hash%2Cnext&sort=-target.date"
	branchQuery := "?pagelen=100&fields=values.name%2Cvalues.target.hash%2Cvalues.heads%2Cnext&sort=-target.date"
	ref := func(name, hash string) string { return `{"name":"` + name + `","target":{"hash":"` + hash + `"}}` }

	lib := api + "acme/lib"
	h.JSON("api.bitbucket.org", lib+"?fields=-project%2C-owner", 200, repoData("lib", "git", `"has_issues":true,"website":"https://lib.example","mainbranch":{"name":"main"},`))
	h.JSON("api.bitbucket.org", lib+"/refs/tags"+tagQuery, 200, `{"values":[`+ref("1.0.0", sha("1"))+`,`+ref("0", sha("4"))+`],"next":"https://api.bitbucket.org`+lib+`/refs/tags?page=2"}`)
	h.JSON("api.bitbucket.org", lib+"/refs/tags?page=2", 200, `{"values":[`+ref("2.0.0", sha("2"))+`]}`)
	h.JSON("api.bitbucket.org", lib+"/refs/branches"+branchQuery, 200, `{"values":[`+ref("main", sha("3"))+`,`+ref("feature/x", sha("2"))+`,`+ref("fix/y", sha("6"))+`,`+ref("hotfix", sha("1"))+`]}`)
	for id, body := range map[string]string{
		sha("1"): `{"name":"acme/lib","homepage":"h"}`,
		sha("3"): `{"name":"acme/lib","support":"x"}`,
		"main":   `{"name":"acme/lib","support":"x"}`,
		sha("4"): `{"name":"acme/lib","support":{"issues":"i"}}`,
		sha("6"): `{"name":"acme/lib","support":{"source":"s"}}`,
	} {
		h.JSON("api.bitbucket.org", lib+"/src/"+id+"/composer.json", 200, body)
	}
	for _, c := range []string{"1", "3", "4", "6"} {
		h.JSON("api.bitbucket.org", lib+"/commit/"+sha(c)+"?fields=date", 200, `{"date":"2024-01-0`+c+`T00:00:00+00:00"}`)
	}

	web := api + "acme/web"
	h.JSON("api.bitbucket.org", web+"?fields=-project%2C-owner", 200, repoData("web", "git", `"website":"","mainbranch":{"name":"release/1"},`))
	h.JSON("api.bitbucket.org", web+"/refs/tags"+tagQuery, 200, `{"values":[]}`)
	h.JSON("api.bitbucket.org", web+"/refs/branches"+branchQuery, 200, `{"values":[`+ref("other", sha("5"))+`,`+ref("release/1", sha("5"))+`]}`)
	h.JSON("api.bitbucket.org", web+"/src/"+sha("5")+"/composer.json", 200, `{"name":"acme/web"}`)
	h.JSON("api.bitbucket.org", web+"/commit/"+sha("5")+"?fields=date", 200, `{"date":"2024-02-02T00:00:00Z"}`)

	h.JSON("api.bitbucket.org", api+"acme/merc?fields=-project%2C-owner", 200, repoData("merc", "hg", ""))
	h.JSON("api.bitbucket.org", api+"acme/merc/refs/tags"+tagQuery, 200, `{"values":[]}`)
	h.JSON("api.bitbucket.org", api+"acme/merc/refs/branches"+branchQuery, 200, `{"values":[]}`)
	h.JSON("api.bitbucket.org", api+"acme/bare?fields=-project%2C-owner", 200, `{"scm":"hg","links":{"clone":[{"name":"https","href":"https://bitbucket.org/acme/bare"}]}}`)
	h.JSON("api.bitbucket.org", api+"acme/private?fields=-project%2C-owner", 403, `{"type":"error"}`)
	h.JSON("api.bitbucket.org", api+"acme/cloned?fields=-project%2C-owner", 404, `{"type":"error"}`)
}

func TestBitbucketDriverMatchesComposer(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := newHostedServer(t, "bitbucket.org", "api.bitbucket.org")
	serveBitbucketRepos(h)
	repos := []string{
		`{"type":"vcs","url":"https://bitbucket.org/acme/lib.git"}`,
		`{"type":"git-bitbucket","url":"https://BitBucket.org/acme/lib/"}`,
		`{"type":"bitbucket","url":"https://bitbucket.org/acme/web"}`,
		`{"type":"bitbucket","url":"https://bitbucket.org/acme/merc"}`,
		`{"type":"bitbucket","url":"https://bitbucket.org/acme/bare"}`,
		`{"type":"bitbucket","url":"https://bitbucket.org/acme/cloned"}`,
		`{"type":"bitbucket","url":"https://bitbucket.org/acme/private"}`,
		`{"type":"bitbucket","url":"https://bitbucket.org/acme/private","allow-git-fallback":false}`,
		`{"type":"bitbucket","url":"https://bitbucket.org/acme/missing","allow-git-fallback":false}`,
		`{"type":"bitbucket","url":"https://bitbucket.org/acme"}`,
		`{"type":"vcs","url":"https://bitbuc` + "K" + `et.org/acme/lib"}`,
	}
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o750); err != nil {
		t.Fatal(err)
	}
	gitIn(t, work, "init", "-q", "-b", "trunk")
	commit(t, work, `{"name":"acme/cloned"}`, "one")
	gitIn(t, work, "tag", "1.0.0")
	gitIn(t, work, "clone", "-q", "--bare", work, filepath.Join(base, "ssh", "acme", "cloned.git"))
	environ := append(h.Environ(gitEnv()), "GIT_SSH_COMMAND="+fakeSSH(t, filepath.Join(base, "ssh")))
	compareVCS(t, repos, environ, func(prefix string) map[string]any {
		return map[string]any{"home": filepath.Join(base, prefix+"home"), "cache-vcs-dir": filepath.Join(base, prefix+"vcs"),
			"cache-repo-dir": filepath.Join(base, prefix+"repo"), "cafile": h.CAFile}
	})
}
