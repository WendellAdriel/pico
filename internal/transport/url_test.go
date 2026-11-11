package transport

import (
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

var urlCases = []string{
	"https://user:secret@example.com/path", "https://ghp_abcdefghijklmnop@github.com/a/b.git",
	"git@github.com:a/b.git", "https://x-token-auth:tok@bitbucket.org/a/b", "https://token@host",
	"https://api.github.com/repositories/9?access_token=abc&x=1", "text before https://u:p@h.com and http://v:q@i.org",
	"https://github.com/a/b/zipball/v1", "https://www.github.com/a/b/archive/v1.0.tar.gz",
	"https://api.github.com/repos/a/b/tarball/v1", "https://api.github.com/repos/a/b/zipball",
	"https://bitbucket.org/a/b/get/v1.zip", "https://gitlab.com/api/v4/projects/a%2Fb/repository/archive.zip?sha=v1",
	"https://ghe.example.com/api/v3/repos/a/b/zipball/v1", "https://gl.example.com/api/v4/projects/9/repository/archive.tar?sha=x",
	"https://gl.example.com:8443/x", "https://gl.example.com/sub/x", "https://repo.packagist.org/p2/a.json",
	"https://codeload.github.com/a", "https://objects.github.com/a", "file:///tmp/x", "ftp://u:p@h/x", "no-host-here",
	"https://github.com/a/b/zipball/v1\n", "https://ghe.example.com/repos/a/b/zipball/v1\n",
	"https://GitHub.com/a/b/ZipBall/v1", "u:p@host", "ssh://user@host:22/x", "https://h:0/x", "https://h:443/x",
}

const urlScript = `
use Composer\Config;
use Composer\Util\Url;
$config = new Config(false);
$config->merge(['config' => ['github-domains' => ['github.com', 'ghe.example.com'], 'gitlab-domains' => ['gitlab.com', 'gl.example.com:8443', 'gl.example.com/sub']]]);
$out = [];
foreach ($input as $url) {
	$row = ['sanitize' => Url::sanitize($url), 'strip' => Url::stripCredentials($url), 'redirect' => Url::isAllowedRedirect($url)];
	$row['origin'] = $url === '' ? '' : Url::getOrigin($config, $url);
	$row['dist'] = $url === '' ? '' : Url::updateDistReference($config, $url, 'REF');
	$out[] = $row;
}
echo json_encode($out);
`

func TestURLMatchesComposer(t *testing.T) {
	inputs := append([]string{}, urlCases...)
	rng := rand.New(rand.NewPCG(7, 7)) // #nosec G404 -- seeded, repeatable test data.
	tokens := []string{"https://", "http://", "git@", "u", ":", "p", "@", "/", "github.com", "gl.example.com", "?access_token=", "&", " ", "ghp_abc123", "zipball", "a", "\n", "abcdef0123456789"}
	for range 3000 {
		var b strings.Builder
		for range 1 + rng.IntN(8) {
			b.WriteString(tokens[rng.IntN(len(tokens))])
		}
		inputs = append(inputs, b.String())
	}
	var want []struct {
		Sanitize string `json:"sanitize"`
		Strip    string `json:"strip"`
		Redirect bool   `json:"redirect"`
		Origin   string `json:"origin"`
		Dist     string `json:"dist"`
	}
	testphp.Composer(t, urlScript, inputs, &want)
	github := []string{"github.com", "ghe.example.com"}
	gitlab := []string{"gitlab.com", "gl.example.com:8443", "gl.example.com/sub"}
	for i, input := range inputs {
		w := want[i]
		if got := Sanitize(input); got != w.Sanitize {
			t.Errorf("Sanitize(%q) = %q, Composer %q", input, got, w.Sanitize)
		}
		if got := StripCredentials(input); got != w.Strip {
			t.Errorf("StripCredentials(%q) = %q, Composer %q", input, got, w.Strip)
		}
		if got := IsAllowedRedirect(input); got != w.Redirect {
			t.Errorf("IsAllowedRedirect(%q) = %v, Composer %v", input, got, w.Redirect)
		}
		if input == "" {
			continue
		}
		if got := Origin(gitlab, input); got != w.Origin {
			t.Errorf("Origin(%q) = %q, Composer %q", input, got, w.Origin)
		}
		if got := UpdateDistReference(github, gitlab, input, "REF"); got != w.Dist {
			t.Errorf("UpdateDistReference(%q) = %q, Composer %q", input, got, w.Dist)
		}
	}
}
