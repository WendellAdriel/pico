package autoload

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
)

var (
	slashRuns = lazyregexp.New(`/+`)
	// leadingUpdirs matches quoted "./" and "../" segments at the start of a pattern.
	leadingUpdirs = lazyregexp.New(`^((?:(?:\\\.){1,2}/)+)`)
	// literalPrefix keeps the part of a pattern before its first unescaped regex metacharacter.
	literalPrefix = lazyregexp.New(`^(([^.+*?\[^\]$(){}=!<>|:\\#-]+|\\[.+*?\[^\]$(){}=!<>|:#-])*).*`)
)

// exclusionPattern turns an exclude-from-classmap entry into a regex for the files it covers, where "*"
// matches within a folder and "**" across folders. An empty install path becomes the working directory,
// which the caller keeps for the package's next entries. A pattern whose base folder does not exist is "".
func (g *generator) exclusionPattern(path, installPath string) (string, string) {
	pattern := slashRuns.ReplaceAllString(lazyregexp.PregQuote(strings.Trim(strings.ReplaceAll(path, `\`, "/"), "/")), "/")
	pattern = strings.NewReplacer(`\*\*`, ".+?", `\*`, "[^/]+?").Replace(pattern)
	updir := ""
	if m := leadingUpdirs.FindStringSubmatchIndex(pattern); m != nil {
		updir = strings.ReplaceAll(pattern[m[2]:m[3]], `\.`, ".")
		pattern = pattern[m[1]:]
	}
	if installPath == "" {
		installPath = filepath.ToSlash(g.cwd)
	}
	resolved, ok := g.facts.Realpath(installPath + "/" + updir)
	if !ok {
		return "", installPath
	}
	return lazyregexp.PregQuote(filepath.ToSlash(resolved)) + "/" + pattern + "($|/)", installPath
}

// exclusionRegex is buildExclusionRegexWithVendorDir: the patterns that can apply under dir, plus the
// vendor folder when dir contains it.
func (g *generator) exclusionRegex(dir string, excluded []string) *regexp.Regexp {
	resolvedDir := g.absolute(dir)
	if strings.HasPrefix(g.vendorPath, resolvedDir+"/") {
		excluded = append(excluded[:len(excluded):len(excluded)], lazyregexp.PregQuote(g.vendorPath+"/"))
	}
	if len(excluded) == 0 {
		return nil
	}
	if g.facts.Exists(dir) {
		real, _ := g.facts.Realpath(dir)
		dirMatch := lazyregexp.PregQuote(filepath.ToSlash(real))
		dirMatchNormalized := lazyregexp.PregQuote(filepath.ToSlash(g.absolute(dir)))
		isSymlink := dirMatch != dirMatchNormalized
		var kept []string
		for _, pattern := range excluded {
			prefix := literalPrefix.ReplaceAllString(pattern, "$1")
			if related(prefix, dirMatch) || isSymlink && related(prefix, dirMatchNormalized) {
				kept = append(kept, pattern)
			}
		}
		excluded = kept
	}
	if len(excluded) == 0 {
		return nil
	}
	return regexp.MustCompile("(" + strings.Join(excluded, "|") + ")")
}

func related(a, b string) bool { return strings.HasPrefix(a, b) || strings.HasPrefix(b, a) }

// absolute normalizes dir, resolving a relative one against the real working directory.
func (g *generator) absolute(dir string) string {
	if fsutil.IsAbsolutePath(dir) {
		return fsutil.NormalizePath(dir)
	}
	return fsutil.NormalizePath(g.realCwd + "/" + dir)
}
