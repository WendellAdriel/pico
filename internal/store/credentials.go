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

// cleanKey is a download key with the credentials dropped from its URL. Keys written before Pico dropped
// them can still hold some.
func cleanKey(key string) string {
	fields := strings.Split(key, " ")
	if len(fields) < 3 || fields[0] != "dist" {
		return key
	}
	fields[2] = WithoutCredentials(fields[2])
	return strings.Join(fields, " ")
}

// keyHost names a key by its URL's host, so a key with credentials can be shown without them.
func keyHost(key string) string {
	fields := strings.Split(key, " ")
	if len(fields) < 3 {
		return "an unknown host"
	}
	if u, err := url.Parse(WithoutCredentials(fields[2])); err == nil && u.Host != "" {
		return u.Host
	}
	return "a local path"
}

// credentialError names what a key's URL carries: a user and password, or the first token parameter.
func credentialError(key string) *CredentialError {
	fields := strings.Split(key, " ")
	e := &CredentialError{URL: WithoutCredentials(fields[2]), Kind: "a user name or password"}
	if _, query, ok := strings.Cut(fields[2], "?"); ok {
		for _, param := range strings.Split(query, "&") {
			name, _, _ := strings.Cut(param, "=")
			if decoded, err := url.QueryUnescape(name); err == nil {
				name = decoded
			}
			if token := strings.ToLower(strings.TrimSuffix(name, "[]")); slices.Contains(tokenParams, token) {
				e.Kind = "an " + token
				if token != "access_token" && token != "auth" {
					e.Kind = "a " + token
				}
				break
			}
		}
	}
	return e
}
