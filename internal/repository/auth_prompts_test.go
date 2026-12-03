package repository

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// authPromptScript runs each case's request through Composer's HttpDownloader, or Forgejo's prompt
// itself, with the case's answers piped in, and reports what it printed and the auth.json it wrote.
const authPromptScript = `
use Composer\Config;
use Composer\Config\JsonConfigSource;
use Composer\IO\BufferIO;
use Composer\Json\JsonFile;
use Composer\Util\Forgejo;
$out = [];
foreach ($input as $case) {
	$home = $case['home'];
	$io = new BufferIO('', Symfony\Component\Console\Output\StreamOutput::VERBOSITY_NORMAL,
		new Symfony\Component\Console\Formatter\OutputFormatter(false, Composer\Factory::createAdditionalStyles()));
	$io->setUserInputs($case['answers']);
	$config = new Config(false);
	$config->merge(['config' => $case['config']]);
	$config->setConfigSource(new JsonConfigSource(new JsonFile($home.'/config.json')));
	$config->setAuthConfigSource(new JsonConfigSource(new JsonFile($home.'/auth.json'), true));
	$http = Composer\Factory::createHttpDownloader($io, $config);
	$result = ['body' => '', 'error' => ''];
	try {
		if ($case['forgejo'] !== '') {
			$result['body'] = (new Forgejo($io, $config, $http))->authorizeOAuthInteractively($case['forgejo'], "\nCould not fetch it") ? 'authorized' : '';
		} else {
			$result['body'] = $http->get($case['url'])->getBody();
		}
	} catch (\Exception $e) {
		$result['error'] = $e->getMessage();
	}
	$result['output'] = str_replace("\r\n", "\n", $io->getOutput());
	$result['auth'] = file_exists($home.'/auth.json') ? file_get_contents($home.'/auth.json') : '';
	$out[] = $result;
}
echo json_encode($out);
`

type authPromptCase struct {
	Name    string         `json:"-"`
	Home    string         `json:"home"`
	Config  map[string]any `json:"config"`
	Answers []string       `json:"answers"`
	URL     string         `json:"url"`
	Forgejo string         `json:"forgejo"`
}

type authPromptResult struct {
	Body   string `json:"body"`
	Error  string `json:"error"`
	Output string `json:"output"`
	Auth   string `json:"auth"`
}

// withToken answers 200 when the request carries the Authorization header want, 401 otherwise.
func withToken(want string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != want {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Requires authentication"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}
}

func basic(user, pass string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
}

// The GitHub, GitLab, Bitbucket and Forgejo token prompts and http-basic's store-auths print what Composer
// prints, with Pico's name, and write the same auth.json.
func TestAuthPromptsMatchComposer(t *testing.T) {
	h := newHostedServer(t, "api.github.com", "gitlab.com", "bitbucket.org", "api.bitbucket.org", "repo.example.org", "forgejo.example.org")
	h.Handle("api.github.com", withToken("token ghp_good"))
	gitlab := http.NewServeMux()
	gitlab.HandleFunc("/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("username") != "ada" || r.FormValue("password") != "pw" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"glat","token_type":"Bearer","refresh_token":"glrt","expires_in":7200,"created_at":1700000000}`))
	})
	gitlab.Handle("/", withToken("Bearer glat"))
	h.Handle("gitlab.com", gitlab)
	h.Handle("bitbucket.org", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != basic("key", "secret") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"bbat","scopes":"repository","expires_in":7200,"refresh_token":"r","token_type":"bearer"}`))
	}))
	h.Handle("api.bitbucket.org", withToken("Bearer bbat"))
	h.Handle("repo.example.org", withToken(basic("me", "pw")))
	h.Handle("forgejo.example.org", withToken(basic("ada", "fjt")))

	base := map[string]any{"cafile": h.CAFile, "github-domains": []string{"github.com"}, "gitlab-domains": []string{"gitlab.com"}}
	with := func(extra map[string]any) map[string]any {
		config := map[string]any{}
		for k, v := range base {
			config[k] = v
		}
		for k, v := range extra {
			config[k] = v
		}
		return config
	}
	githubURL := "https://api.github.com/repos/acme/private"
	cases := []authPromptCase{
		{Name: "github token", Config: base, Answers: []string{"ghp_good"}, URL: githubURL},
		{Name: "github hostname", Config: with(map[string]any{"github-expose-hostname": true}), Answers: []string{"ghp_good"}, URL: githubURL},
		{Name: "github invalid token", Config: base, Answers: []string{"nope"}, URL: githubURL},
		{Name: "github no token", Config: base, Answers: []string{""}, URL: githubURL},
		{Name: "gitlab password", Config: base, Answers: []string{"ada", "pw"}, URL: "https://gitlab.com/api/v4/projects/acme%2Fprivate"},
		{Name: "gitlab wrong password", Config: base, Answers: []string{"ada", "nope", "ada", "nope", "ada", "nope"}, URL: "https://gitlab.com/api/v4/projects/acme%2Fprivate"},
		{Name: "bitbucket consumer", Config: base, Answers: []string{"key", "secret"}, URL: "https://api.bitbucket.org/2.0/repositories/acme/private"},
		{Name: "bitbucket no key", Config: base, Answers: []string{""}, URL: "https://api.bitbucket.org/2.0/repositories/acme/private"},
		{Name: "store-auths true", Config: with(map[string]any{"store-auths": true}), Answers: []string{"me", "pw"}, URL: "https://repo.example.org/p.json"},
		{Name: "store-auths false", Config: with(map[string]any{"store-auths": false}), Answers: []string{"me", "pw"}, URL: "https://repo.example.org/p.json"},
		{Name: "store-auths prompt yes", Config: with(map[string]any{"store-auths": "prompt"}), Answers: []string{"me", "pw", ""}, URL: "https://repo.example.org/p.json"},
		{Name: "store-auths prompt no", Config: with(map[string]any{"store-auths": "prompt"}), Answers: []string{"me", "pw", "maybe", "n"}, URL: "https://repo.example.org/p.json"},
		{Name: "forgejo token", Config: base, Answers: []string{"ada", "fjt"}, Forgejo: "forgejo.example.org"},
		{Name: "forgejo invalid token", Config: base, Answers: []string{"ada", "nope"}, Forgejo: "forgejo.example.org"},
	}
	environ := h.Environ(gitEnv())
	composerCases := make([]authPromptCase, len(cases))
	for i, c := range cases {
		composerCases[i] = c
		composerCases[i].Home = t.TempDir()
	}
	var want []authPromptResult
	testphp.ComposerEnv(t, authPromptScript, environ, composerCases, &want)

	for i, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			home := t.TempDir()
			got := runAuthPrompt(t, c, home, environ)
			w := want[i]
			w.Output = normalizeAuthOutput(w.Output, composerCases[i].Home, true)
			got.Output = normalizeAuthOutput(got.Output, home, false)
			w.Auth, got.Auth = normalizeAuthOutput(w.Auth, "", false), normalizeAuthOutput(got.Auth, "", false)
			if got != w {
				t.Errorf("pico:\n%+v\ncomposer:\n%+v", got, w)
			}
		})
	}
}

func runAuthPrompt(t *testing.T, c authPromptCase, home string, environ []string) authPromptResult {
	t.Helper()
	lookup := func(name string) (string, bool) { return gitutil.LookupEnv(environ, name) }
	config := composerconfig.New(func(string) (string, bool) { return "", false }, false, home)
	values, err := phpjson.DecodeString(`{"config":`+string(mustJSON(t, c.Config))+`}`, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.Merge(values.(*phpjson.Array), "test"); err != nil {
		t.Fatal(err)
	}
	config.Source = jsonfile.NewConfigSource(jsonfile.New(filepath.Join(home, "config.json")), false)
	config.AuthSource = jsonfile.NewConfigSource(jsonfile.New(filepath.Join(home, "auth.json")), true)
	var output bytes.Buffer
	io := transport.TerminalIO{IO: &ui.IO{In: strings.NewReader(strings.Join(c.Answers, "\n") + "\n"), Out: &output, Err: &output, Verbosity: ui.Normal, Interactive: true}}
	auth := transport.NewAuth(config, io, nil)
	auth.GitConfig = func(context.Context, string) (string, bool) { return "", false }
	settings, err := transport.SettingsFrom(config, lookup)
	if err != nil {
		t.Fatal(err)
	}
	settings.UserAgent = transport.UserAgent(transport.UserAgentInfo{})
	dl, err := transport.New(settings, auth, io, transport.NewProxies(func(name string) string { v, _ := lookup(name); return v }))
	if err != nil {
		t.Fatal(err)
	}
	result := authPromptResult{}
	if c.Forgejo != "" {
		ok, err := auth.ForgejoInteractive(t.Context(), c.Forgejo, "\nCould not fetch it")
		if err != nil {
			result.Error = err.Error()
		} else if ok {
			result.Body = "authorized"
		}
	} else if resp, err := dl.Get(t.Context(), c.URL, transport.Options{}); err != nil {
		result.Error = err.Error()
	} else {
		result.Body = string(resp.Body)
	}
	result.Output = output.String()
	if data, err := os.ReadFile(filepath.Join(home, "auth.json")); err == nil { // #nosec G304 -- the test's own home.
		result.Auth = string(data)
	}
	return result
}

var (
	tokenTime       = regexp.MustCompile(`\d{4}-\d{2}-\d{2}\+\d{4}`)
	tokenExpiration = regexp.MustCompile(`("access-token-expiration": )\d+`)
	composerName    = strings.NewReplacer("composer config", "pico config", "used by composer)", "used by pico)", "Composer", "Pico")
)

// normalizeAuthOutput leaves out what differs between two runs: the home folder, the minute in a GitHub
// token's name, and the second a Bitbucket token expires. Composer's lines get Pico's name.
func normalizeAuthOutput(text, home string, composer bool) string {
	if home != "" {
		text = strings.ReplaceAll(text, home, "HOME")
	}
	if composer {
		text = composerName.Replace(text)
	}
	text = tokenTime.ReplaceAllString(text, "DATE")
	return tokenExpiration.ReplaceAllString(text, "${1}EXPIRES")
}
