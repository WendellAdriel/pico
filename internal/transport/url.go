// Package transport fetches files over HTTP the way Composer's HttpDownloader does: credentials per
// origin, proxies, TLS settings, retries and bounded parallel requests.
package transport

import (
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpurl"
)

// nonSecretCredentials are user names services use as fixed markers, safe to show in messages.
var nonSecretCredentials = []string{"private-token", "x-token-auth", "oauth2", "gitlab-ci-token", "x-oauth-basic"}

// GitHubTokenPattern is GitHub::GITHUB_TOKEN_REGEX.
var GitHubTokenPattern = lazyregexp.New(`^([a-f0-9]{12,}|gh[a-z]_[a-zA-Z0-9_.-]+|github_pat_[a-zA-Z0-9_]+)$`)

var (
	accessTokenPattern  = lazyregexp.New(`([&?]access_token=)[^&]+`)
	userinfoPattern     = lazyregexp.New(`(?:([A-Za-z0-9][A-Za-z0-9+.-]*://)|\A)([^:/\s?#]*)(?::([^\s/?#]*))?@`)
	userinfoOnlyPattern = lazyregexp.New(`([A-Za-z0-9][A-Za-z0-9+.-]*://)([^:/\s?#]*)(?::([^\s/?#]*))?@`)
	httpPrefixPattern   = lazyregexp.New(`^[hH][tT][tT][pP][sS]?://$`)
)

// Host returns parse_url's host for rawURL, or "" when it has none.
func Host(rawURL string) string {
	if u := phpurl.Parse(rawURL); u != nil && u.Host != nil {
		return *u.Host
	}
	return ""
}

// Scheme returns parse_url's scheme for rawURL, or "" when it has none.
func Scheme(rawURL string) string {
	if u := phpurl.Parse(rawURL); u != nil && u.Scheme != nil {
		return *u.Scheme
	}
	return ""
}

// Origin is Url::getOrigin: the key Composer stores credentials under for rawURL.
func Origin(gitlabDomains []string, rawURL string) string {
	if strings.HasPrefix(rawURL, "file://") {
		return rawURL
	}
	origin := ""
	if u := phpurl.Parse(rawURL); u != nil {
		if u.Host != nil {
			origin = *u.Host
		}
		if u.HasPort && u.Port != 0 {
			origin += ":" + strconv.Itoa(u.Port)
		}
	}
	if strings.HasSuffix(origin, ".github.com") && origin != "codeload.github.com" {
		return "github.com"
	}
	if origin == "repo.packagist.org" {
		return "packagist.org"
	}
	if origin == "" {
		origin = rawURL
	}
	if !strings.Contains(origin, "/") && !slices.Contains(gitlabDomains, origin) {
		for _, domain := range gitlabDomains {
			bare := domainWithoutPort(domain)
			if domain != "" && (bare == origin || strings.HasPrefix(bare, origin+"/")) {
				return domain
			}
		}
	}
	return origin
}

// domainWithoutPort drops a port right after the host, as `{^([^/]+):\d+}` does in getOrigin.
func domainWithoutPort(domain string) string {
	slash := strings.IndexByte(domain, '/')
	host := domain
	if slash >= 0 {
		host = domain[:slash]
	}
	for colon := strings.LastIndexByte(host, ':'); colon > 0; colon = strings.LastIndexByte(host[:colon], ':') {
		if colon+1 < len(domain) && isDigit(domain[colon+1]) {
			end := colon + 1
			for end < len(domain) && isDigit(domain[end]) {
				end++
			}
			return domain[:colon] + domain[end:]
		}
	}
	return domain
}

// IsAllowedRedirect reports whether Composer follows a redirect to rawURL: only http and https.
func IsAllowedRedirect(rawURL string) bool {
	scheme := strings.ToLower(Scheme(rawURL))
	return scheme == "http" || scheme == "https"
}

// Sanitize is Url::sanitize: it hides passwords, tokens and access_token parameters in text.
func Sanitize(text string) string {
	text = accessTokenPattern.ReplaceAllString(text, "${1}***")
	if !strings.Contains(text, "@") {
		return text
	}
	return replaceUserinfo(userinfoPattern, text, func(prefix, user, password string) string {
		user = SanitizeUsername(user)
		if password != "" {
			return prefix + user + ":***@"
		}
		return prefix + user + "@"
	})
}

// StripCredentials is Url::stripCredentials: it removes credentials from URLs that get stored.
func StripCredentials(text string) string {
	return replaceUserinfo(userinfoOnlyPattern, text, func(prefix, user, password string) string {
		if password == "" && !httpPrefixPattern.MatchString(prefix) {
			return prefix + user + "@"
		}
		return prefix
	})
}

func replaceUserinfo(pattern *lazyregexp.Regexp, text string, replace func(prefix, user, password string) string) string {
	var b strings.Builder
	last := 0
	for _, m := range pattern.FindAllStringSubmatchIndex(text, -1) {
		b.WriteString(text[last:m[0]])
		group := func(i int) string {
			if m[2*i] < 0 {
				return ""
			}
			return text[m[2*i]:m[2*i+1]]
		}
		b.WriteString(replace(group(1), group(2), group(3)))
		last = m[1]
	}
	b.WriteString(text[last:])
	return b.String()
}

// SanitizeUsername is Url::sanitizeUsername: tokens and long values keep only their first 3 bytes.
func SanitizeUsername(user string) string {
	if slices.Contains(nonSecretCredentials, user) {
		return user
	}
	if GitHubTokenPattern.MatchString(user) || len(user) >= 12 {
		return user[:3] + "***"
	}
	return user
}

var (
	githubLegacyArchive = lazyregexp.New(`^[hH][tT][tT][pP][sS]?://(?:[wW][wW][wW]\.)?[gG][iI][tT][hH][uU][bB]\.[cC][oO][mM]/([^/]+)/([^/]+)/([zZ][iI][pP]|[tT][aA][rR])[bB][aA][lL][lL]/(.+)\n?$`)
	githubWebArchive    = lazyregexp.New(`^[hH][tT][tT][pP][sS]?://(?:[wW][wW][wW]\.)?[gG][iI][tT][hH][uU][bB]\.[cC][oO][mM]/([^/]+)/([^/]+)/[aA][rR][cC][hH][iI][vV][eE]/.+\.([zZ][iI][pP]|[tT][aA][rR])(?:\.[gG][zZ])?\n?$`)
	githubAPIArchive    = lazyregexp.New(`^[hH][tT][tT][pP][sS]?://[aA][pP][iI]\.[gG][iI][tT][hH][uU][bB]\.[cC][oO][mM]/[rR][eE][pP][oO][sS]/([^/]+)/([^/]+)/([zZ][iI][pP]|[tT][aA][rR])[bB][aA][lL][lL](?:/.+)?\n?$`)
	bitbucketArchive    = lazyregexp.New(`^[hH][tT][tT][pP][sS]?://(?:[wW][wW][wW]\.)?[bB][iI][tT][bB][uU][cC][kK][eE][tT]\.[oO][rR][gG]/([^/]+)/([^/]+)/[gG][eE][tT]/(.+)\.([zZ][iI][pP]|[tT][aA][rR]\.[gG][zZ]|[tT][aA][rR]\.[bB][zZ]2)\n?$`)
	gitlabArchive       = lazyregexp.New(`^[hH][tT][tT][pP][sS]?://(?:[wW][wW][wW]\.)?[gG][iI][tT][lL][aA][bB]\.[cC][oO][mM]/[aA][pP][iI]/[vV][34]/[pP][rR][oO][jJ][eE][cC][tT][sS]/([^/]+)/[rR][eE][pP][oO][sS][iI][tT][oO][rR][yY]/[aA][rR][cC][hH][iI][vV][eE]\.([zZ][iI][pP]|[tT][aA][rR]\.[gG][zZ]|[tT][aA][rR]\.[bB][zZ]2|[tT][aA][rR])\?[sS][hH][aA]=.+\n?$`)
	githubDomainArchive = lazyregexp.New(`(/[rR][eE][pP][oO][sS]/[^/]+/[^/]+/(?:[zZ][iI][pP]|[tT][aA][rR])[bB][aA][lL][lL])(?:/.+)?(\n?)$`)
	gitlabDomainArchive = lazyregexp.New(`(/[aA][pP][iI]/[vV][34]/[pP][rR][oO][jJ][eE][cC][tT][sS]/[^/]+/[rR][eE][pP][oO][sS][iI][tT][oO][rR][yY]/[aA][rR][cC][hH][iI][vV][eE]\.(?:[zZ][iI][pP]|[tT][aA][rR]\.[gG][zZ]|[tT][aA][rR]\.[bB][zZ]2|[tT][aA][rR])\?[sS][hH][aA]=).+(\n?)$`)
)

// UpdateDistReference is Url::updateDistReference: it points a hosted archive URL at ref.
func UpdateDistReference(githubDomains, gitlabDomains []string, rawURL, ref string) string {
	host := Host(rawURL)
	switch {
	case host == "api.github.com" || host == "github.com" || host == "www.github.com":
		for _, pattern := range []*lazyregexp.Regexp{githubLegacyArchive, githubWebArchive, githubAPIArchive} {
			if m := pattern.FindStringSubmatch(rawURL); m != nil {
				return "https://api.github.com/repos/" + m[1] + "/" + m[2] + "/" + m[3] + "ball/" + ref
			}
		}
	case host == "bitbucket.org" || host == "www.bitbucket.org":
		if m := bitbucketArchive.FindStringSubmatch(rawURL); m != nil {
			return "https://bitbucket.org/" + m[1] + "/" + m[2] + "/get/" + ref + "." + m[4]
		}
	case host == "gitlab.com" || host == "www.gitlab.com":
		if m := gitlabArchive.FindStringSubmatch(rawURL); m != nil {
			return "https://gitlab.com/api/v4/projects/" + m[1] + "/repository/archive." + m[2] + "?sha=" + ref
		}
	case slices.Contains(githubDomains, host):
		return replaceLast(githubDomainArchive, rawURL, "/"+ref)
	case slices.Contains(gitlabDomains, host):
		return replaceLast(gitlabDomainArchive, rawURL, ref)
	}
	return rawURL
}

// replaceLast replaces the match of an end-anchored pattern with its first group followed by ref. PCRE's
// $ also matches before a final newline, which the second group keeps.
func replaceLast(pattern *lazyregexp.Regexp, rawURL, ref string) string {
	m := pattern.FindStringSubmatchIndex(rawURL)
	if m == nil {
		return rawURL
	}
	return rawURL[:m[0]] + rawURL[m[2]:m[3]] + ref + rawURL[m[4]:m[5]]
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}
