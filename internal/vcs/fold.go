package vcs

import "strings"

// asciiFold hides K (U+212A) and ſ (U+017F) behind invalid bytes of the same length. Go's (?i)
// folds them onto k and s, while Composer's case-insensitive patterns only fold ASCII letters.
var asciiFold = strings.NewReplacer("K", "\xff\xff\xff", "ſ", "\xff\xff")

// pattern is a compiled regular expression, eager or lazy.
type pattern interface {
	MatchString(s string) bool
	FindStringSubmatchIndex(s string) []int
}

// matchFold is re.MatchString for a (?i) pattern, folding ASCII letters only.
func matchFold(re pattern, s string) bool { return re.MatchString(asciiFold.Replace(s)) }

// submatchFold is re.FindStringSubmatch for a (?i) pattern, folding ASCII letters only.
func submatchFold(re pattern, s string) []string {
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
