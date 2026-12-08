package vcs

import (
	"context"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
)

// URL patterns from the supports() checks of the hg, fossil, svn and perforce drivers.
var (
	hgHostURL      = lazyregexp.New(`(?i)(^(?:https?|ssh)://(?:[^@]+@)?bitbucket.org|https://(?:.*?)\.kilnhg.com)`)
	fossilHostURL  = lazyregexp.New(`(?i)(^(?:https?|ssh)://(?:[^@]@)?(?:chiselapp\.com|fossil\.))`)
	fossilPathURL  = lazyregexp.New(`/fossil/|\.fossil`)
	svnURL         = lazyregexp.New(`(?i)(^svn://|^svn\+ssh://|svn\.)`)
	perforceURL    = lazyregexp.New(`(?i)\b(perforce|p4)\b`)
	p4Transport    = lazyregexp.New(`(?i)^[\t\n\v\f\r ]*(?:rsh|jsh)[\t\n\v\f\r ]*:`)
	p4Port         = lazyregexp.New(`(?i)^(?:(?:tcp|ssl)(?:4|6|46|64)?:)?(?:\[[0-9a-f:.]+\]|[a-z0-9._][a-z0-9._-]*)(?::[a-z0-9._][a-z0-9._-]*)?$`)
	svnAuthFailure = lazyregexp.New(`(?i)authorization failed:|authentication failed`)
)

// probe runs a VCS binary the way ProcessExecutor::execute does and reports a zero exit.
func probe(ctx context.Context, env *Env, dir string, args ...string) (stderr string, ok bool) {
	_, stderr, ok = (&gitutil.Git{Environ: env.Environ}).Run(ctx, dir, args...)
	return stderr, ok
}

// localRepository is the local-path branch of the hg and fossil checks: an existing directory where
// the binary's info command succeeds.
func localRepository(ctx context.Context, env *Env, url string, args ...string) bool {
	if !IsLocalPath(url) {
		return false
	}
	dir := PlatformPath(url)
	if !fsutil.IsDir(dir) {
		return false
	}
	_, ok := probe(ctx, env, dir, args...)
	return ok
}
