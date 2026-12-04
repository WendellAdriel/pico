package store

import (
	"net/url"
	"slices"
	"strings"
)

// tokenParams are the query parameters that carry credentials in dist URLs.
var tokenParams = []string{"access_token", "private_token", "token", "auth"}

// WithoutCredentials drops a URL's userinfo and token parameters, so keys work across machines and never
// hold a secret. A URL without them comes back unchanged.
func WithoutCredentials(rawURL string) string {
	if scheme, rest, ok := strings.Cut(rawURL, "://"); ok {
		end := strings.IndexAny(rest, "/?#")
		if end < 0 {
			end = len(rest)
		}
		if at := strings.LastIndex(rest[:end], "@"); at >= 0 {
			rawURL = scheme + "://" + rest[at+1:]
		}
	}
	base, query, ok := strings.Cut(rawURL, "?")
	if !ok {
		return rawURL
	}
	params := strings.Split(query, "&")
	params = slices.DeleteFunc(params, func(param string) bool {
		name, _, _ := strings.Cut(param, "=")
		if decoded, err := url.QueryUnescape(name); err == nil {
			name = decoded
		}
		return slices.Contains(tokenParams, strings.ToLower(strings.TrimSuffix(name, "[]")))
	})
	if len(params) == 0 {
		return base
	}
	return base + "?" + strings.Join(params, "&")
}
