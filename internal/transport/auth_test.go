package transport

import (
	"context"
	"testing"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/testphp"
)

const authScript = `
use Composer\Config;
use Composer\IO\NullIO;
use Composer\Util\AuthHelper;
$out = [];
foreach ($input as $case) {
	$config = new Config(false);
	$config->merge(['config' => ['gitlab-domains' => ['gitlab.com', 'gl.example.com'], 'github-domains' => ['github.com']]]);
	$io = new NullIO();
	foreach ($case['auths'] as $origin => $auth) {
		$io->setAuthentication($origin, $auth[0], $auth[1]);
	}
	$helper = new AuthHelper($io, $config);
	$options = $helper->addAuthenticationOptions([], $case['origin'], $case['url']);
	$out[] = ['headers' => $options['http']['header'], 'ssl' => $options['ssl'] ?? null,
		'strip' => AuthHelper::stripCredentialHeadersOnRedirect(['http' => ['header' => ['Authorization: x', ' cookie : y', 'User-Agent: z']]], $case['url'], $case['redirect'])['http']['header']];
}
echo json_encode($out);
`

func TestAuthHeadersMatchComposer(t *testing.T) {
	type authCase struct {
		Auths    map[string][2]*string `json:"auths"`
		Origin   string                `json:"origin"`
		URL      string                `json:"url"`
		Redirect string                `json:"redirect"`
	}
	pair := func(u string, p *string) [2]*string { return [2]*string{&u, p} }
	cases := []authCase{
		{map[string][2]*string{}, "example.org", "https://example.org/p.json", "https://example.org/x"},
		{map[string][2]*string{"example.org": pair("user", str("pass"))}, "example.org", "https://example.org/p.json", "https://EXAMPLE.org:443/y"},
		{map[string][2]*string{"example.org": pair("user", nil)}, "example.org", "https://example.org/p.json", "http://example.org/y"},
		{map[string][2]*string{"example.org": pair("tok", str("bearer"))}, "example.org", "https://example.org/p.json", "https://cdn.example.org/y"},
		{map[string][2]*string{"example.org": pair(`["X-A: 1","X-B: 2"]`, str("custom-headers"))}, "example.org", "https://example.org/p.json", "https://example.org:8443/"},
		{map[string][2]*string{"example.org": pair(`{"a":1}`, str("custom-headers"))}, "example.org", "https://example.org/p.json", "ftp://example.org/"},
		{map[string][2]*string{"example.org": pair(`{"a":"X-A: 1"}`, str("custom-headers"))}, "example.org", "https://example.org/p.json", "https://example.org/"},
		{map[string][2]*string{"example.org": pair(`{"z":"X-Z: 1","a":"X-A: 2","m":"X-M: 3","b":"X-B: 4"}`, str("custom-headers"))}, "example.org", "https://example.org/p.json", "https://example.org/"},
		{map[string][2]*string{"example.org": pair(`null`, str("custom-headers"))}, "example.org", "https://example.org/p.json", "https://example.org/"},
		{map[string][2]*string{"github.com": pair("ghp_token", str("x-oauth-basic"))}, "github.com", "https://api.github.com/repos/a/b", "https://codeload.github.com/a"},
		{map[string][2]*string{"github.com": pair("ghp_token", str("x-oauth-basic"))}, "github.com", "https://github.com/a/b.git", "https://github.com/a"},
		{map[string][2]*string{"github.com": pair("ghp_token", str("x-oauth-basic"))}, "api.github.com", "https://api.github.com/x", "https://api.github.com/y"},
		{map[string][2]*string{"gitlab.com": pair("tok", str("oauth2"))}, "gitlab.com", "https://gitlab.com/api/v4/projects/1", "https://gitlab.com/x"},
		{map[string][2]*string{"gitlab.com": pair("tok", str("private-token"))}, "gitlab.com", "https://gitlab.com/api/v4/projects/1", "https://gitlab.com/x"},
		{map[string][2]*string{"gitlab.com": pair("gitlab-ci-token", str("job"))}, "gitlab.com", "https://gitlab.com/api/v4/projects/1/packages/composer/p.json", "https://gitlab.com/x"},
		{map[string][2]*string{"gitlab.com": pair("job", str("gitlab-ci-token"))}, "gitlab.com", "https://gitlab.com/api/v4/projects/1/repository/archive.zip", "https://gitlab.com/x"},
		{map[string][2]*string{"other.com": pair("tok", str("oauth2"))}, "other.com", "https://other.com/a", "https://other.com/x"},
		{map[string][2]*string{"bitbucket.org": pair("x-token-auth", str("tok"))}, "bitbucket.org", "https://bitbucket.org/a/b/get/v1.zip", "https://bbuseruploads.s3.amazonaws.com/x"},
		{map[string][2]*string{"bitbucket.org": pair("x-token-auth", str("tok"))}, "bitbucket.org", "https://bitbucket.org/a/b/downloads/f.zip", "https://bitbucket.org/x"},
		{map[string][2]*string{"bitbucket.org": pair("x-token-auth", str("tok"))}, "api.bitbucket.org", "https://api.bitbucket.org/2.0/x", "https://api.bitbucket.org/y"},
		{map[string][2]*string{"bitbucket.org": pair("key", str("secret"))}, "bitbucket.org", BitbucketTokenURL, "https://bitbucket.org/x"},
		{map[string][2]*string{"example.org": pair("client-certificate", str(`{"local_cert":"/c.pem","passphrase":"p"}`))}, "example.org", "https://example.org/", "https://example.org/x"},
	}
	var want []struct {
		Headers []string          `json:"headers"`
		SSL     map[string]string `json:"ssl"`
		Strip   []string          `json:"strip"`
	}
	testphp.Composer(t, authScript, cases, &want)
	config := testConfig(t, map[string]any{"gitlab-domains": []any{"gitlab.com", "gl.example.com"}, "github-domains": []any{"github.com"}})
	for i, c := range cases {
		creds := composerconfig.Authentications{}
		for origin, a := range c.Auths {
			creds[origin] = Credentials{Username: *a[0], Password: a[1]}
		}
		auth := NewAuth(config, &testIO{}, creds)
		got := auth.Apply(c.Origin, c.URL)
		w := want[i]
		if !equalStrings(got.Headers, w.Headers) || !equalMaps(got.ClientCert, w.SSL) {
			t.Errorf("case %d: %q %v, Composer %q %v", i, got.Headers, got.ClientCert, w.Headers, w.SSL)
		}
		if strip := StripCredentialHeaders([]string{"Authorization: x", " cookie : y", "User-Agent: z"}, c.URL, c.Redirect); !equalStrings(strip, w.Strip) {
			t.Errorf("case %d redirect to %s: %q, Composer %q", i, c.Redirect, strip, w.Strip)
		}
	}
}

// A redirect to another origin keeps only Composer #13384's safe headers (after 2.11.4, so not compared
// with the pinned PHAR above): custom headers such as X-Api-Key can carry credentials.
func TestRedirectToAnotherOriginKeepsOnlySafeHeaders(t *testing.T) {
	headers := []string{"Authorization: Bearer a", "X-Api-Key: k", "Private-Token: t", "Cookie: c", "Accept-Foo: f",
		" accept-encoding : gzip", "Accept: application/json", "Proxy-Authorization: Basic p", "USER-AGENT: pico", "If-None-Match: e"}
	for _, c := range []struct {
		to   string
		want []string
	}{
		{"https://cdn.example.net/x.zip", []string{" accept-encoding : gzip", "Accept: application/json", "Proxy-Authorization: Basic p", "USER-AGENT: pico", "If-None-Match: e"}},
		{"https://repo.example.org:8443/x.zip", []string{" accept-encoding : gzip", "Accept: application/json", "Proxy-Authorization: Basic p", "USER-AGENT: pico", "If-None-Match: e"}},
		{"https://repo.example.org/other.zip", headers},
	} {
		if got := StripCredentialHeaders(headers, "https://repo.example.org/x.zip", c.to); !equalStrings(got, c.want) {
			t.Errorf("redirect to %s kept %q, want %q", c.to, got, c.want)
		}
	}
}

func TestGitLabTokenFromConfig(t *testing.T) {
	config := testConfig(t, map[string]any{
		"gitlab-domains": []any{"gitlab.com", "gl.example.com"},
		"gitlab-token":   map[string]any{"gl.example.com": map[string]any{"username": "private-token", "token": "abc"}},
	})
	auth := NewAuth(config, &testIO{}, nil)
	auth.GitConfig = func(context.Context, string) (string, bool) { return "", false }
	if !auth.GitLabFromConfig(t.Context(), "gl.example.com:8443") {
		t.Fatal("no token found for a port-qualified origin")
	}
	creds, _ := auth.Get("gl.example.com:8443")
	if creds.Username != "abc" || password(creds) != "private-token" {
		t.Fatalf("got %+v", creds)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestGitHubMessageMatchesComposer(t *testing.T) {
	bodies := []string{`{"message":"Bad credentials"}`, `{"MESSAGE":"x"}`, `{"message":1}`, `{"message":null}`, `["message"]`, `"message"`, `{"a":{"message":"x"}}`, `not json`, `{"message":"a","message":"b"}`}
	var want []any
	testphp.Composer(t, `echo json_encode(array_map(function ($body) {
		$decoded = json_decode($body, true);
		return is_array($decoded) && isset($decoded['message']) && is_string($decoded['message']) ? $decoded['message'] : false;
	}, $input));`, bodies, &want)
	for i, body := range bodies {
		var got any = false
		if message, ok := gitHubMessage([]byte(body)); ok {
			got = message
		}
		if got != want[i] {
			t.Errorf("gitHubMessage(%s) = %v, Composer %v", body, got, want[i])
		}
	}
}
