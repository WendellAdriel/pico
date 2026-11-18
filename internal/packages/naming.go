package packages

import (
	"regexp"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
)

var (
	platformPackage = lazyregexp.New(`(?i)^(?:php(?:-64bit|-ipv6|-zts|-debug)?|hhvm|(?:ext|lib)-[a-z0-9](?:[_.-]?[a-z0-9]+)*|composer(?:-(?:plugin|runtime)-api)?)$`)
	packageName     = lazyregexp.New(`(?i)^[a-z0-9](?:[_.-]?[a-z0-9]+)*/[a-z0-9](?:(?:[_.]|-{1,2})?[a-z0-9]+)*$`)
	camelCase       = lazyregexp.New(`([a-z])([A-Z])|([A-Z])([A-Z][a-z])`)
	reservedNames   = []string{"nul", "con", "prn", "aux", "com1", "com2", "com3", "com4", "com5", "com6", "com7", "com8", "com9", "lpt1", "lpt2", "lpt3", "lpt4", "lpt5", "lpt6", "lpt7", "lpt8", "lpt9"}
)

// IsPlatformPackage is PlatformRepository::isPlatformPackage: php, extensions, libraries and Composer's APIs.
// No platform name has a slash, so vendor/package names skip the pattern.
func IsPlatformPackage(name string) bool {
	return !strings.Contains(name, "/") && isASCII(name) && platformPackage.MatchString(name)
}

// NamingError is ValidatingArrayLoader::hasPackageNamingError; it is empty for a valid name.
func NamingError(name string, isLink bool) string {
	if IsPlatformPackage(name) {
		return ""
	}
	if !isASCII(name) || !packageName.MatchString(name) {
		return name + ` is invalid, it should have a vendor name, a forward slash, and a package name. The vendor and package name can be words separated by -, . or _. The complete name should match "^[a-z0-9]([_.-]?[a-z0-9]+)*/[a-z0-9](([_.]?|-{0,2})[a-z0-9]+)*$".`
	}
	vendor, project, _ := strings.Cut(asciiLower(name), "/")
	if slices.Contains(reservedNames, vendor) || slices.Contains(reservedNames, project) {
		return name + " is reserved, package and vendor names can not match any of: " + strings.Join(reservedNames, ", ") + "."
	}
	if strings.HasSuffix(name, ".json") {
		return name + " is invalid, package names can not end in .json, consider renaming it or perhaps using a -json suffix instead."
	}
	if strings.ContainsAny(name, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		if isLink {
			return name + " is invalid, it should not contain uppercase characters. Please use " + asciiLower(name) + " instead."
		}
		suggest := asciiLower(camelCase.ReplaceAllString(name, "${1}${3}-${2}${4}"))
		return name + " is invalid, it should not contain uppercase characters. We suggest using " + suggest + " instead."
	}
	return ""
}

// isASCII guards the name patterns: Go's (?i) folds K (U+212A) and ſ (U+017F) into k and s, while
// PCRE's ASCII patterns never match a non-ASCII name.
func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// NameToRegexp is BasePackage::packageNameToRegexp: a case-insensitive whole-name pattern where "*"
// matches anything.
func NameToRegexp(pattern string) *regexp.Regexp {
	quoted := strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, `.*`)
	return regexp.MustCompile(`^` + FoldASCII(quoted) + `\n?$`)
}

// FoldASCII makes a quoted pattern match ASCII letters in either case. It spells out [aA] classes
// because Go's (?i) also folds K (U+212A) and ſ (U+017F), which PCRE's byte patterns never match.
func FoldASCII(quoted string) string {
	var b strings.Builder
	for i := range len(quoted) {
		c := quoted[i]
		switch {
		case 'a' <= c && c <= 'z':
			b.WriteString("[" + string(c) + string(c-'a'+'A') + "]")
		case 'A' <= c && c <= 'Z':
			b.WriteString("[" + string(c-'A'+'a') + string(c) + "]")
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// NamesToRegexp is BasePackage::packageNamesToRegexp: a case-insensitive pattern that matches any of
// the names exactly, where "*" matches anything.
func NamesToRegexp(patterns []string) *regexp.Regexp {
	quoted := make([]string, len(patterns))
	for i, pattern := range patterns {
		quoted[i] = FoldASCII(strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, `.*`))
	}
	return regexp.MustCompile(`^(?:` + strings.Join(quoted, "|") + `)$`)
}
