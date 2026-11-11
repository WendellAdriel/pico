package transport

import (
	"testing"

	"github.com/WendellAdriel/pico/internal/phpurl"
)

var urlSeeds = []string{
	"https://user:pa%40ss@example.com:8443/p.json?x=1#f", "http://[::1]:80/", "git@github.com:acme/lib.git", "ssh://git@gitlab.com:2222/a/b",
	"https://api.github.com/repos/a/b/zipball/abc", "https://gitlab.example/api/v4/projects/a%2Fb/repository/archive.zip?sha=abc",
	"https://bitbucket.org/a/b/get/abc.zip", "file:///tmp/x", "//host/path", "http://", "https://x:y@", "", "%", "http://a b/",
}

// The URL helpers see repository URLs from composer.json and remote metadata, so they must not panic on any input.
func FuzzURLHelpers(f *testing.F) {
	for _, seed := range urlSeeds {
		f.Add(seed, "example.com, .example.org:443, 10.0.0.0/8, [::1]")
	}
	f.Fuzz(func(_ *testing.T, rawURL, noProxy string) {
		domains := []string{"gitlab.com", "gitlab.example"}
		_ = Sanitize(rawURL)
		_ = StripCredentials(rawURL)
		_ = SanitizeUsername(rawURL)
		_ = Host(rawURL)
		_ = Scheme(rawURL)
		_ = Origin(domains, rawURL)
		_ = IsAllowedRedirect(rawURL)
		_ = UpdateDistReference([]string{"github.com"}, domains, rawURL, "0123456789abcdef0123456789abcdef01234567")
		_ = NewNoProxy(noProxy).Match(rawURL)
		_ = phpurl.Parse(rawURL)
		_ = phpurl.RawURLDecode(rawURL)
	})
}
