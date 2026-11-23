package authfile

import (
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

const composerAuth = `{
    "http-basic": {"nova.laravel.com": {"username": "me@example.com", "password": "0123"}},
    "bearer": {"satis.dedoc.co": "abc123"},
    "github-oauth": {"github.com": "ghp_x"},
    "gitlab-token": {"gitlab.com": "glpat", "git.example.com": {"username": "bot", "token": "t"}},
    "gitlab-oauth": {"gitlab.example.org": "oauth"},
    "bitbucket-oauth": {"bitbucket.org": {"consumer-key": "k", "consumer-secret": "s"}, "bitbucket.example.com": {"consumer-key": "k2", "consumer-secret": "s2", "access-token": "at", "access-token-expiration": 1700000000}},
    "forgejo-token": {"codeberg.org": {"username": "me", "token": "f"}},
    "client-certificate": {"repo.example.com": {"local_cert": "/c.pem", "passphrase": "p"}},
    "custom-headers": {"repo.example.com": ["X-Token: 1", "X-Team: a"]}
}`

func TestPicoAuthYAMLRoundTrip(t *testing.T) {
	auth, err := phpjson.Decode([]byte(composerAuth), true)
	if err != nil {
		t.Fatal(err)
	}
	yaml, err := Write(auth.(*phpjson.Array))
	if err != nil {
		t.Fatal(err)
	}
	want := `# Credentials for this project. Never commit this file.
nova.laravel.com:
  username: me@example.com
  password: "0123"
satis.dedoc.co:
  bearer: abc123
github.com:
  github-token: ghp_x
gitlab.com:
  gitlab-token: glpat
git.example.com:
  gitlab-token:
    username: bot
    token: t
gitlab.example.org:
  gitlab-oauth: oauth
bitbucket.org:
  bitbucket-key: k
  bitbucket-secret: s
bitbucket.example.com:
  bitbucket-key: k2
  bitbucket-secret: s2
  bitbucket-access-token: at
  bitbucket-access-token-expiration: 1700000000
codeberg.org:
  forgejo-user: me
  forgejo-token: f
repo.example.com:
  certificate:
    local_cert: /c.pem
    passphrase: p
  headers: ["X-Token: 1", "X-Team: a"]
`
	if string(yaml) != want {
		t.Errorf("got\n%s\nwant\n%s", yaml, want)
	}
	back, err := Read(yaml)
	if err != nil {
		t.Fatal(err)
	}
	if !phpjson.Equal(back, auth) {
		t.Errorf("round trip changed the credentials:\n%s", phpjson.MustEncode(back, 0))
	}
	// A numeric-looking password written plain keeps its text.
	plain, err := Read([]byte("example.com:\n  username: u\n  password: 0123\n"))
	if err != nil || phpjson.Path(plain, "http-basic", "example.com", "password") != "0123" {
		t.Errorf("plain password: %v %v", err, phpjson.MustEncode(plain, 0))
	}
}

func TestReadAuthRejects(t *testing.T) {
	for content, wantInError := range map[string]string{
		"example.com:\n  pasword: x\n":                 "line 2",
		"example.com:\n  username: u\n":                "password",
		"example.com:\n  bitbucket-key: k\n":           "bitbucket-secret",
		"example.com:\n  bitbucket-access-token: t\n":  "bitbucket-key",
		"example.com: token\n":                         "line 1",
		"example.com:\n  bearer: [x]\n":                "bearer",
		"example.com:\n  headers: X-Token\n":           "headers",
		"example.com:\n  bearer: a\nexample.com: {}\n": "line 3",
	} {
		if _, err := Read([]byte(content)); err == nil || !strings.Contains(err.Error(), wantInError) {
			t.Errorf("%q: error %v, want one naming %q", content, err, wantInError)
		}
	}
}
