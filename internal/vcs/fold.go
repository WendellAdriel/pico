package vcs

import (
	"regexp"
	"strings"
)

// asciiFold hides K (U+212A) and ſ (U+017F) behind invalid bytes of the same length. Go's (?i)
// folds them onto k and s, while Composer's case-insensitive patterns only fold ASCII letters.
var asciiFold = strings.NewReplacer("K", "\xff\xff\xff", "ſ", "\xff\xff")

// matchFold is re.MatchString for a (?i) pattern, folding ASCII letters only.
func matchFold(re *regexp.Regexp, s string) bool { return re.MatchString(asciiFold.Replace(s)) }

// submatchFold is re.FindStringSubmatch for a (?i) pattern, folding ASCII letters only.
func submatchFold(re *regexp.Regexp, s string) []string {
	idx := re.FindStringSubmatchIndex(asciiFold.Replace(s))
	if idx == nil {
		return nil
	}
	m := make([]string, len(idx)/2)
	for i := range m {
		if idx[2*i] >= 0 {
			m[i] = s[idx[2*i]:idx[2*i+1]]
		}
	}
	return m
}
