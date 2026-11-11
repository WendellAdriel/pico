package jsonschema

import (
	"slices"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpfilter"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
)

var documents = []string{
	`{}`,
	`null`,
	`[]`,
	`"text"`,
	`{"name": "acme/app", "description": "An app"}`,
	`{"name": "Acme/App", "type": 1, "license": ["MIT", 2], "keywords": "x"}`,
	`{"name": "acme/app\n", "version": "1.0.0", "time": "2020-01-01"}`,
	`{"version": "v1.2.3-beta2"}`,
	`{"version": "not a version"}`,
	`{"version": "dev-main"}`,
	`{"require": {"php": ">=8.1", "ext-json": 1}, "require-dev": []}`,
	`{"require": [], "autoload": {"psr-4": {"App\\": "src/"}, "classmap": "x"}}`,
	`{"authors": [{"name": "A", "email": "a@example.com", "homepage": "https://example.com"}]}`,
	`{"authors": [{"email": "not-an-email", "homepage": "nope"}, {"name": 5}]}`,
	`{"authors": [{"name": "A", "email": "\"quoted\"@example.com"}, {"name": "B", "email": "a@[127.0.0.1]"}]}`,
	`{"authors": {"name": "A"}}`,
	`{"support": {"email": "x@y", "issues": "http://x", "source": "ftp://host:99999/x"}}`,
	`{"homepage": "https://example.com/a b"}`,
	`{"config": {"process-timeout": "abc", "sort-packages": "yes", "platform": {"php": 8}}}`,
	`{"config": {"process-timeout": 5, "preferred-install": {"*": "dist", "a/b": "bad"}, "github-protocols": ["git", "ssh", "ftp"]}}`,
	`{"config": {"audit": {"abandoned": "maybe", "ignore": {"CVE-1": 1}}, "allow-plugins": {"a/b": "yes"}}}`,
	`{"config": {"policy": {"ignore-me": true, "package": true, "custom": {"block": "nope"}}}}`,
	`{"config": {"cache-files-ttl": -5, "cache-files-maxsize": 7, "discard-changes": "sometimes"}}`,
	`{"config": {"http-basic": {"example.org": {"username": "u"}}, "github-oauth": {"github.com": 5}}}`,
	`{"config": {"bitbucket-oauth": {"bitbucket.org": {"consumer-key": "k"}}, "gitlab-token": {"gitlab.com": {"token": 1}}}}`,
	`{"repositories": [{"type": "composer", "url": "https://repo.example"}, {"type": "vcs"}, {"type": "unknown", "url": 1}, false]}`,
	`{"repositories": {"a": {"type": "path", "url": "../x", "options": {"symlink": "yes"}}, "packagist.org": false}}`,
	`{"repositories": [{"type": "package", "package": {"name": "a/b"}}]}`,
	`{"scripts": {"test": ["phpunit", 5], "build": 1}, "scripts-descriptions": {"test": 1}}`,
	`{"extra": "x", "bin": "a", "minimum-stability": "unstable", "prefer-stable": "yes"}`,
	`{"suggest": {"a/b": 1}, "provide": {"a/b": ["1"]}, "conflict": "x", "replace": {"a/b": null}}`,
	`{"archive": {"exclude": "x", "name": 5}, "abandoned": 1, "non-feature-branches": "main"}`,
	`{"funding": [{"type": "github", "url": "nope"}, {"type": 1}], "readme": 1}`,
	`{"php-ext": {"extension-name": 1, "priority": 120, "configure-options": [{"name": "with Space"}]}}`,
	`{"$schema": "https://getcomposer.org/schema.json", "unknown-key": 1, "1": 2, "": 3}`,
	`{"autoload": {"files": [1, "x"], "exclude-from-classmap": "y", "psr-0": {"": ["a", 1]}}}`,
	`{"include-path": [1], "target-dir": 5, "default-branch": "x"}`,
	`{"http-basic": {"example.org": {"username": "u", "password": "p"}}, "github-oauth": {"github.com": "t"}}`,
	`{"bearer": {"example.org": 1}, "gitlab-oauth": {"x": {"token": 2}}, "forgejo-token": {"a": 1}}`,
}

func TestValidateMatchesComposer(t *testing.T) {
	var want [][][]string
	testphp.Composer(t, `$out = [];
		foreach ($input as $json) {
			$row = [];
			foreach ([Composer\Json\JsonFile::LAX_SCHEMA, Composer\Json\JsonFile::STRICT_SCHEMA, Composer\Json\JsonFile::AUTH_SCHEMA] as $mode) {
				try {
					Composer\Json\JsonFile::validateJsonSchema('src', json_decode($json), $mode);
					$row[] = [];
				} catch (Composer\Json\JsonValidationException $e) {
					$row[] = $e->getErrors();
				}
			}
			$out[] = $row;
		}
		echo json_encode($out);`, documents, &want)
	for i, document := range documents {
		data, err := phpjson.DecodeString(document, false)
		if err != nil {
			t.Fatalf("%s: %v", document, err)
		}
		for j, mode := range []Mode{Lax, Strict, Auth} {
			got := Validate(data, mode)
			if !slices.Equal(got, want[i][j]) {
				t.Errorf("Validate(%s, %d):\n got  %q\n want %q", document, mode, got, want[i][j])
			}
		}
	}
}

var formatInputs = []string{
	"a@example.com", "a.b+c@example.co.uk", "a@b", "a@b.c1", "a@1b.com", "a@-b.com", "a@b-.com", "a@b.c-d",
	"a..b@example.com", ".a@example.com", "a.@example.com", "\"a b\"@example.com", "\"a\\\"b\"@example.com",
	"ü@exämple.com", "ü@example.com", "a@xn--bcher-kva.ch", "a@[127.0.0.1]", "a@[IPv6:::1]", "a@[ipv6:1:2:3:4:5:6:7:8]",
	"a@[IPv6:1:2:3:4:5:6:7:8:9]", "a@[IPv6:1::2:3:4:5:6:7]", "a@[IPv6:::ffff:127.0.0.1]", "a@[IPv6:1:2:3:4:5:6:1.2.3.4]",
	"a@[256.0.0.1]", "a@example.com\n", " a@example.com", "a@EXAMPLE.COM", "a@exa_mple.com",
	"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa@example.com",
	"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa@example.com",
	"a@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.com",
	"a@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.com",
	"https://example.com", "http://user:pass@host:8080/p/a?q=1#f", "https://ex..ample.com", "http://host:0/",
	"http://host:00/", "http://host:65536", "HTTP://EXAMPLE.COM", "https://[::1]:80/", "https://exa mple.com",
	"mailto:a@example.com", "mailto:nope", "news:comp.lang", "tel:+1 (555) 123", "urn:isbn:1", "file:///etc",
	"data:", "ftp://host/a b", "https://example.com\n", "example.com", "//example.com", "git@github.com:a/b",
}

func TestFormatsMatchPHP(t *testing.T) {
	var want [][2]bool
	testphp.Composer(t, `$out = [];
		foreach ($input as $s) {
			$out[] = [
				null !== filter_var($s, FILTER_VALIDATE_EMAIL, FILTER_NULL_ON_FAILURE | FILTER_FLAG_EMAIL_UNICODE),
				JsonSchema\Tool\Validator\UriValidator::isValid($s),
			];
		}
		echo json_encode($out);`, formatInputs, &want)
	for i, s := range formatInputs {
		if got := phpfilter.ValidEmail(s, true); got != want[i][0] {
			t.Errorf("phpfilter.ValidEmail(%q) = %v, want %v", s, got, want[i][0])
		}
		if got := validURI(s); got != want[i][1] {
			t.Errorf("validURI(%q) = %v, want %v", s, got, want[i][1])
		}
	}
}
