package vcs

import (
	"context"
	"strings"

	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
)

// URL patterns from the supports() checks of the drivers that come with Phase 12. Pico detects these
// repositories so it can report them as unsupported instead of trying the next driver.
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
	if !isDir(dir) {
		return false
	}
	_, ok := probe(ctx, env, dir, args...)
	return ok
}

// SupportsHg is HgDriver::supports.
func SupportsHg(ctx context.Context, env *Env, url string, deep bool) (bool, error) {
	if matchFold(hgHostURL, url) || localRepository(ctx, env, url, "hg", "summary") {
		return true, nil
	}
	if !deep {
		return false, nil
	}
	_, ok := probe(ctx, env, "", "hg", "identify", "--", url)
	return ok, nil
}

// SupportsFossil is FossilDriver::supports.
func SupportsFossil(ctx context.Context, env *Env, url string, _ bool) (bool, error) {
	return matchFold(fossilHostURL, url) || fossilPathURL.MatchString(url) || localRepository(ctx, env, url, "fossil", "info"), nil
}

// SupportsPerforce is PerforceDriver::supports with Perforce::checkServerExists.
func SupportsPerforce(ctx context.Context, env *Env, url string, deep bool) (bool, error) {
	if !deep && !matchFold(perforceURL, url) {
		return false, nil
	}
	if matchFold(p4Transport, url) || !matchFold(p4Port, url) {
		return false, nil
	}
	_, ok := probe(ctx, env, "", "p4", "-p", url, "info", "-s")
	return ok, nil
}

// SupportsSvn is SvnDriver::supports: an svn URL, or one svn info accepts or asks credentials for.
func SupportsSvn(ctx context.Context, env *Env, url string, deep bool) (bool, error) {
	if strings.HasPrefix(url, "/") || len(url) > 1 && url[1] == ':' || strings.HasPrefix(url, `\\`) {
		url = "file://" + strings.ReplaceAll(url, `\`, "/")
	}
	if matchFold(svnURL, url) {
		return true, nil
	}
	if !deep && !IsLocalPath(url) {
		return false, nil
	}
	stderr, ok := probe(ctx, env, "", "svn", "info", "--non-interactive", "--", url)
	return ok || matchFold(svnAuthFailure, stderr), nil
}
