package transport

import (
	"context"
	"strings"
)

// The VCS drivers and Git util authorize hosted repositories through these, as Composer's GitHub,
// GitLab and Bitbucket utils do.

// GitHubOAuth is GitHub::authorizeOAuth: the github.accesstoken git config for a GitHub domain.
func (a *Auth) GitHubOAuth(ctx context.Context, origin string) bool {
	return a.githubFromGitConfig(ctx, origin)
}

// GitHubInteractive is GitHub::authorizeOAuthInteractively.
func (a *Auth) GitHubInteractive(ctx context.Context, origin, message string) (bool, error) {
	return a.githubInteractive(ctx, origin, message)
}

// GitLabInteractive is GitLab::authorizeOAuthInteractively.
func (a *Auth) GitLabInteractive(ctx context.Context, scheme, origin, message string) (bool, error) {
	return a.gitlabInteractive(ctx, scheme, origin, message)
}

// BitbucketOAuth is Bitbucket::authorizeOAuth: the bitbucket.accesstoken git config for bitbucket.org.
func (a *Auth) BitbucketOAuth(ctx context.Context, origin string) bool {
	if origin != "bitbucket.org" {
		return false
	}
	token, ok := a.gitConfig(ctx, "bitbucket.accesstoken")
	if !ok {
		return false
	}
	a.set(origin, "x-token-auth", strings.TrimSpace(token))
	return true
}

// BitbucketInteractive is Bitbucket::authorizeOAuthInteractively.
func (a *Auth) BitbucketInteractive(ctx context.Context, origin, message string) (bool, error) {
	return a.bitbucketInteractive(ctx, origin, message)
}

// BitbucketRequestToken is Bitbucket::requestToken: an access token for an OAuth consumer.
func (a *Auth) BitbucketRequestToken(ctx context.Context, origin, key, secret string) (string, error) {
	return a.bitbucketRequestToken(ctx, origin, key, secret)
}

// BitbucketToken is Bitbucket::getToken: the access token the last consumer exchange returned.
func (a *Auth) BitbucketToken() string { return a.bitbucketToken }

// Interactive reports whether credentials may be prompted for.
func (a *Auth) Interactive() bool { return a.interactive() }

// IsRateLimited is GitHub::isRateLimited: whether the headers say no API calls remain.
func IsRateLimited(headers []string) bool { return isRateLimited(headers) }

// RateLimit is GitHub::getRateLimit: the hourly limit and reset time, "?" when absent.
func RateLimit(headers []string) (limit, reset string) { return rateLimit(headers) }
