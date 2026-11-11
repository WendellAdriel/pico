package transport

import (
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

const noProxyScript = `
use Composer\Util\NoProxyPattern;
$out = [];
foreach ($input['patterns'] as $pattern) {
	$p = new NoProxyPattern($pattern);
	$row = [];
	foreach ($input['urls'] as $url) {
		$row[] = $p->test($url);
	}
	$out[] = $row;
}
echo json_encode($out);
`

func TestNoProxyMatchesComposer(t *testing.T) {
	patterns := []string{
		"", "*", "*,example.com", "example.com", ".example.com", "EXAMPLE.com:443", "example.com:80", "10.0.0.0/8",
		"10.0.0.1", "::1", "[::1]:8080", "2001:db8::/32", "192.168.1.1/33", "192.168.0.0/16, other.org", "host:0",
		"host:65536", "10.0.0.0/x", "::ffff:10.0.0.0/104", "[::1", "a b,c", "0", "fe80::1%eth0", "010.0.0.1",
		"1.2.3.4/0", "1.2.3.4/+8", "1.2.3.4/ 8", "1.2.3.4/08", "host: 80",
	}
	urls := []string{
		"http://example.com", "https://example.com", "https://sub.example.com/x", "http://Example.COM:8080",
		"http://10.1.2.3/", "https://[::1]:8080/", "http://[::1]/", "http://[2001:db8::5]/", "http://192.168.3.4",
		"http://other.org", "http://notexample.com", "ftp://example.com", "http://0/", "x", "http://host",
		"http://10.0.0.1:81", "http://[::ffff:10.1.1.1]/", "http://a", "http://c:99",
	}
	rng := rand.New(rand.NewPCG(9, 9)) // #nosec G404 -- seeded, repeatable test data.
	tokens := []string{"10.", "0.", "1", "/", "8", ":", "::", "[", "]", "ex", ".com", ",", " ", "ffff", "a"}
	for range 300 {
		var b strings.Builder
		for range 1 + rng.IntN(6) {
			b.WriteString(tokens[rng.IntN(len(tokens))])
		}
		patterns = append(patterns, b.String())
		urls = append(urls, "http://"+b.String())
	}
	var want [][]bool
	testphp.Composer(t, noProxyScript, map[string]any{"patterns": patterns, "urls": urls}, &want)
	for i, pattern := range patterns {
		n := NewNoProxy(pattern)
		for j, u := range urls {
			if got := n.Match(u); got != want[i][j] {
				t.Errorf("NoProxy(%q).Match(%q) = %v, Composer %v", pattern, u, got, want[i][j])
			}
		}
	}
}

const proxyScript = `
use Composer\Util\Http\ProxyManager;
$out = [];
foreach ($input as $case) {
	foreach (['http_proxy', 'HTTP_PROXY', 'cgi_http_proxy', 'https_proxy', 'HTTPS_PROXY', 'no_proxy', 'NO_PROXY'] as $name) {
		unset($_SERVER[$name]);
	}
	foreach ($case['env'] as $name => $value) {
		$_SERVER[$name] = $value;
	}
	ProxyManager::reset();
	try {
		$proxy = ProxyManager::getInstance()->getProxyForRequest($case['url']);
		$url = (new ReflectionProperty($proxy, 'url'));
		$url->setAccessible(true);
		$options = $proxy->getContextOptions();
		$out[] = ['url' => $url->getValue($proxy), 'status' => $proxy->getStatus(), 'auth' => $options['http']['header'] ?? null];
	} catch (\Exception $e) {
		$out[] = ['error' => $e->getMessage()];
	}
}
echo json_encode($out);
`

func TestProxiesMatchComposer(t *testing.T) {
	type proxyCase struct {
		Env map[string]string `json:"env"`
		URL string            `json:"url"`
	}
	cases := []proxyCase{
		{map[string]string{}, "https://example.com"},
		{map[string]string{"http_proxy": "proxy:3128"}, "http://example.com"},
		{map[string]string{"HTTP_PROXY": "http://u%40x:p%3A@proxy:3128"}, "http://example.com"},
		{map[string]string{"http_proxy": "proxy"}, "http://example.com"},
		{map[string]string{"https_proxy": "https://proxy"}, "https://example.com"},
		{map[string]string{"https_proxy": "socks5://proxy"}, "https://example.com"},
		{map[string]string{"https_proxy": "socks5://proxy:1080"}, "https://example.com"},
		{map[string]string{"https_proxy": "http://proxy:0"}, "https://example.com"},
		{map[string]string{"https_proxy": "http://proxy\n:80"}, "https://example.com"},
		{map[string]string{"https_proxy": "/just/a/path"}, "https://example.com"},
		{map[string]string{"https_proxy": "http://user@proxy:8080", "no_proxy": "example.com"}, "https://api.example.com"},
		{map[string]string{"https_proxy": "http://user@proxy:8080", "NO_PROXY": "other.com"}, "https://api.example.com"},
		{map[string]string{"cgi_http_proxy": "cgi:81"}, "http://example.com"},
		{map[string]string{"http_proxy": "", "HTTP_PROXY": "upper:82"}, "http://example.com"},
		{map[string]string{"https_proxy": "HTTP://Proxy:8080"}, "ftp://example.com"},
		{map[string]string{"https_proxy": "http://:@proxy:8080"}, "https://example.com"},
	}
	var want []struct {
		URL    *string `json:"url"`
		Status string  `json:"status"`
		Auth   *string `json:"auth"`
		Error  string  `json:"error"`
	}
	testphp.Composer(t, proxyScript, cases, &want)
	for i, c := range cases {
		p := NewProxies(func(name string) string { return c.Env[name] })
		proxy, err := p.For(c.URL)
		w := want[i]
		switch {
		case err != nil || w.Error != "":
			if err == nil || err.Error() != w.Error {
				t.Errorf("%v: error %v, Composer %q", c.Env, err, w.Error)
			}
		case proxy == nil:
			if w.URL != nil || w.Status != "" {
				t.Errorf("%v: no proxy, Composer %v %q", c.Env, *w.URL, w.Status)
			}
		default:
			gotURL := ""
			if proxy.URL != nil {
				gotURL = proxy.URL.Scheme + "://" + proxy.URL.Host
			}
			wantURL := ""
			if w.URL != nil {
				wantURL = *w.URL
			}
			wantAuth := ""
			if w.Auth != nil {
				wantAuth = strings.TrimPrefix(*w.Auth, "Proxy-Authorization: ")
			}
			if gotURL != wantURL || proxy.Status != w.Status || proxy.Authorization != wantAuth {
				t.Errorf("%v: %q %q %q, Composer %q %q %q", c.Env, gotURL, proxy.Status, proxy.Authorization, wantURL, w.Status, wantAuth)
			}
		}
	}
}
