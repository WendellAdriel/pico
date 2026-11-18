package packages

import (
	"crypto/md5" // #nosec G501 -- mirror URLs use the MD5 Composer computes, not a security hash.
	"encoding/hex"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// DistURLs is getDistUrls: the dist URL with each mirror, preferred mirrors first.
func (p *Package) DistURLs() []string {
	return p.urls(p.DistURL, p.DistMirrors, p.DistReference, p.DistType, "dist")
}

// SourceURLs is getSourceUrls: the source URL with each git or hg mirror, preferred mirrors first.
func (p *Package) SourceURLs() []string {
	return p.urls(p.SourceURL, p.SourceMirrors, p.SourceReference, p.SourceType, "source")
}

func (p *Package) urls(base *string, mirrors any, reference, kind *string, urlType string) []string {
	if base == nil || *base == "" || *base == "0" {
		return nil
	}
	first := *base
	if urlType == "dist" && strings.Contains(first, "%") {
		first = processMirrorURL(first, p.name, p.version, stringOf(reference), stringOf(kind), p.prettyVersion)
	}
	urls := []string{first}
	list, _ := mirrors.(*phpjson.Array)
	if list == nil {
		return urls
	}
	for _, value := range list.Values() {
		mirror, _ := value.(*phpjson.Array)
		if mirror == nil {
			continue
		}
		raw, _ := mirror.GetString("url")
		mirrorURL, _ := raw.(string)
		switch {
		case urlType == "dist":
			mirrorURL = processMirrorURL(mirrorURL, p.name, p.version, stringOf(reference), stringOf(kind), p.prettyVersion)
		case stringOf(kind) == "git" || stringOf(kind) == "hg":
			mirrorURL = processGitMirrorURL(mirrorURL, p.name, first, stringOf(kind))
		default:
			continue
		}
		if slices.Contains(urls, mirrorURL) {
			continue
		}
		if preferred, _ := mirror.GetString("preferred"); phpjson.Truthy(preferred) {
			urls = append([]string{mirrorURL}, urls...)
		} else {
			urls = append(urls, mirrorURL)
		}
	}
	return urls
}

func stringOf(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

var hexReference = lazyregexp.New(`^([a-f0-9]*|%reference%)$`)

// processMirrorURL is ComposerMirror::processUrl.
func processMirrorURL(mirrorURL, name, version, reference, kind, prettyVersion string) string {
	if reference != "" && reference != "0" && !hexReference.MatchString(reference) {
		reference = md5Hex(reference)
	}
	if strings.Contains(version, "/") {
		version = md5Hex(version)
	}
	return strings.NewReplacer("%package%", name, "%version%", version, "%reference%", reference, "%type%", kind, "%prettyVersion%", prettyVersion).Replace(mirrorURL)
}

var (
	githubSource    = lazyregexp.New(`^(?:(?:https?|git)://github\.com/|git@github\.com:)([^/]+)/(.+?)(?:\.git)?$`)
	bitbucketSource = lazyregexp.New(`^https://bitbucket\.org/([^/]+)/(.+?)(?:\.git)?/?$`)
)

// processGitMirrorURL is ComposerMirror::processGitUrl.
func processGitMirrorURL(mirrorURL, name, url, kind string) string {
	if match := githubSource.FindStringSubmatch(url); match != nil {
		url = "gh-" + match[1] + "/" + match[2]
	} else if match := bitbucketSource.FindStringSubmatch(url); match != nil {
		url = "bb-" + match[1] + "/" + match[2]
	} else {
		url = replaceUnsafeURLBytes(strings.Trim(url, "/"))
	}
	return strings.NewReplacer("%package%", name, "%normalizedUrl%", url, "%type%", kind).Replace(mirrorURL)
}

// replaceUnsafeURLBytes is preg_replace('{[^a-z0-9_.-]}i', '-'), which works on bytes, so each byte of a
// multibyte character becomes its own dash.
func replaceUnsafeURLBytes(url string) string {
	b := []byte(url)
	for i, c := range b {
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', c == '_', c == '.', c == '-':
		default:
			b[i] = '-'
		}
	}
	return string(b)
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s)) // #nosec G401 -- see the import.
	return hex.EncodeToString(sum[:])
}
