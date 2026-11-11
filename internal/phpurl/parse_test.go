package phpurl

import (
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

type parsed struct {
	OK       bool    `json:"ok"`
	Scheme   *string `json:"scheme"`
	Host     *string `json:"host"`
	Port     *int    `json:"port"`
	User     *string `json:"user"`
	Pass     *string `json:"pass"`
	Path     *string `json:"path"`
	Query    *string `json:"query"`
	Fragment *string `json:"fragment"`
}

func toParsed(u *URL) parsed {
	if u == nil {
		return parsed{}
	}
	p := parsed{OK: true, Scheme: u.Scheme, Host: u.Host, User: u.User, Pass: u.Pass, Path: u.Path, Query: u.Query, Fragment: u.Fragment}
	if u.HasPort {
		port := u.Port
		p.Port = &port
	}
	return p
}

var parseCases = []string{
	"", ":", "::", "/", "//", "///", "?", "#", "a", "a:", ":80", "a:80", "a.com:80", "a.com:80/x", "a.com:123456",
	"http://example.com", "https://user:pa:ss@host:8080/p/a?q=1#f", "http://[::1]:80/x", "http://[::1]/",
	"file:///c:/dir/file.txt", "file:///tmp/x", "file://host/x", "FILE:///c:/x", "mailto:a@b.c", "zlib:x",
	"//example.com/path", "//example.com:81", "http://host:/x", "http://host:99999", "http://host:abc",
	"http://@host", "http://u@h@host/x", "http://host?x", "http://host#x", "http://host/?", "http://host/#",
	"git@github.com:owner/repo.git", "ssh://git@github.com/owner/repo", "github.com:owner/repo",
	"https://api.github.com/repos/a/b/zipball/abc?access_token=t", "C:\\path\\file", "c:/x", "/abs/path",
	"http://h\x01st/p\x7f", "http://host:0", "http://host:00080/", "x:1/", "x:12345678", "a?b:1", "?a:1",
	"http:///x", "http://:80", "http://h:8a", "a:/b", "http:", "http:/", "http://", "http://h", "https://h:443",
}

const parseScript = `
$out = [];
foreach ($input as $url) {
	$r = parse_url($url);
	if ($r === false) { $out[] = ['ok' => false]; continue; }
	$r['ok'] = true;
	$out[] = $r;
}
echo json_encode($out, JSON_INVALID_UTF8_SUBSTITUTE);
`

func TestParseMatchesPHP(t *testing.T) {
	inputs := append([]string{}, parseCases...)
	rng := rand.New(rand.NewPCG(5, 5)) // #nosec G404 -- seeded, repeatable test data.
	const alphabet = "ab:/@?#[]1.80-+_ \x01%"
	for range 4000 {
		var b strings.Builder
		for range rng.IntN(16) {
			b.WriteByte(alphabet[rng.IntN(len(alphabet))])
		}
		inputs = append(inputs, b.String())
	}
	tokens := []string{"http", "FILE", "://", "//", "/", "@", ":", "80", "65536", "[::1]", "?", "#", "u", "c:", "\\", "."}
	for range 4000 {
		var b strings.Builder
		for range rng.IntN(8) {
			b.WriteString(tokens[rng.IntN(len(tokens))])
		}
		inputs = append(inputs, b.String())
	}
	var want []parsed
	testphp.Composer(t, parseScript, inputs, &want)
	for i, input := range inputs {
		got := toParsed(Parse(input))
		if !equal(got, want[i]) {
			t.Errorf("Parse(%q) = %s, PHP %s", input, show(got), show(want[i]))
		}
	}
}

func equal(a, b parsed) bool {
	same := func(x, y *string) bool { return (x == nil) == (y == nil) && (x == nil || *x == *y) }
	samePort := (a.Port == nil) == (b.Port == nil) && (a.Port == nil || *a.Port == *b.Port)
	return a.OK == b.OK && same(a.Scheme, b.Scheme) && same(a.Host, b.Host) && samePort && same(a.User, b.User) &&
		same(a.Pass, b.Pass) && same(a.Path, b.Path) && same(a.Query, b.Query) && same(a.Fragment, b.Fragment)
}

func show(p parsed) string {
	if !p.OK {
		return "false"
	}
	var b strings.Builder
	part := func(name string, v *string) {
		if v != nil {
			b.WriteString(" " + name + "=" + *v)
		}
	}
	part("scheme", p.Scheme)
	part("host", p.Host)
	if p.Port != nil {
		b.WriteString(" port=" + strconv.Itoa(*p.Port))
	}
	part("user", p.User)
	part("pass", p.Pass)
	part("path", p.Path)
	part("query", p.Query)
	part("fragment", p.Fragment)
	return "{" + b.String() + " }"
}
