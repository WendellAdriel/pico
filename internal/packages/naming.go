package packages

import (
	"regexp"
	"slices"
	"strings"
)

var (
	platformPackage = regexp.MustCompile(`(?i)^(?:php(?:-64bit|-ipv6|-zts|-debug)?|hhvm|(?:ext|lib)-[a-z0-9](?:[_.-]?[a-z0-9]+)*|composer(?:-(?:plugin|runtime)-api)?)$`)
	packageName     = regexp.MustCompile(`(?i)^[a-z0-9](?:[_.-]?[a-z0-9]+)*/[a-z0-9](?:(?:[_.]|-{1,2})?[a-z0-9]+)*$`)
	camelCase       = regexp.MustCompile(`([a-z])([A-Z])|([A-Z])([A-Z][a-z])`)
	reservedNames   = []string{"nul", "con", "prn", "aux", "com1", "com2", "com3", "com4", "com5", "com6", "com7", "com8", "com9", "lpt1", "lpt2", "lpt3", "lpt4", "lpt5", "lpt6", "lpt7", "lpt8", "lpt9"}
)

// IsPlatformPackage is PlatformRepository::isPlatformPackage: php, extensions, libraries and Composer's APIs.
func IsPlatformPackage(name string) bool { return isASCII(name) && platformPackage.MatchString(name) }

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
