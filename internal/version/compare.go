// Package version ports composer/semver and Composer's version handling: normalizing versions, parsing
// constraints, matching, intervals and sorting, with PHP's version_compare underneath.
package version

import (
	"math"
	"strings"
)

// CompareVersions is PHP's version_compare without an operator: -1, 0 or 1. It follows PHP 8.4 and later,
// which drop an empty last component ("1.0." equals "1.0").
func CompareVersions(a, b string) int {
	if a == "" || b == "" {
		switch {
		case a == "" && b == "":
			return 0
		case a != "":
			return 1
		}
		return -1
	}
	if a[0] != '#' {
		a = canonicalize(a)
	}
	if b[0] != '#' {
		b = canonicalize(b)
	}

	compare := 0
	p1, p2 := a, b
	more1, more2 := true, true
	for p1 != "" && p2 != "" && more1 && more2 {
		var part1, part2 string
		part1, p1, more1 = strings.Cut(p1, ".")
		part2, p2, more2 = strings.Cut(p2, ".")
		compare = compareParts(part1, part2)
		if compare != 0 {
			break
		}
	}
	if compare != 0 {
		return compare
	}
	switch {
	case more1:
		if isDigit(firstByte(p1)) {
			return 1
		}
		return CompareVersions(p1, "#N#")
	case more2:
		if isDigit(firstByte(p2)) {
			return -1
		}
		return CompareVersions("#N#", p2)
	}
	return 0
}

// VersionCompare is PHP's version_compare with an operator. An unknown operator reports false, where PHP
// throws; callers only pass Composer's operators.
func VersionCompare(a, b, operator string) bool {
	compare := CompareVersions(a, b)
	switch operator {
	case "<", "lt":
		return compare == -1
	case "<=", "le":
		return compare != 1
	case ">", "gt":
		return compare == 1
	case ">=", "ge":
		return compare != -1
	case "==", "=", "eq":
		return compare == 0
	case "!=", "<>", "ne":
		return compare != 0
	}
	return false
}

func compareParts(p1, p2 string) int {
	digit1, digit2 := isDigit(firstByte(p1)), isDigit(firstByte(p2))
	switch {
	case digit1 && digit2:
		return sign(strtol(p1), strtol(p2))
	case !digit1 && !digit2:
		return compareSpecialForms(p1, p2)
	case digit1:
		return compareSpecialForms("#N#", p2)
	}
	return compareSpecialForms(p1, "#N#")
}

// canonicalize is php_canonicalize_version: separators become dots, and a dot splits digits from letters.
func canonicalize(version string) string {
	var b strings.Builder
	b.Grow(len(version) * 2)
	b.WriteByte(version[0])
	last := version[0]
	lastWritten := func() byte {
		s := b.String()
		return s[len(s)-1]
	}
	for i := 1; i < len(version); i++ {
		c := version[i]
		switch {
		case c == '-' || c == '_' || c == '+':
			if lastWritten() != '.' {
				b.WriteByte('.')
			}
		case (isNonDigit(last) && isDigit(c)) || (isDigit(last) && isNonDigit(c)):
			if lastWritten() != '.' {
				b.WriteByte('.')
			}
			b.WriteByte(c)
		case !isAlnum(c):
			if lastWritten() != '.' {
				b.WriteByte('.')
			}
		default:
			b.WriteByte(c)
		}
		last = c
	}
	return strings.TrimSuffix(b.String(), ".")
}

var specialForms = []struct {
	name  string
	order int
}{
	{"dev", 0}, {"alpha", 1}, {"a", 1}, {"beta", 2}, {"b", 2}, {"RC", 3}, {"rc", 3}, {"#", 4}, {"pl", 5}, {"p", 5},
}

// compareSpecialForms matches each form by prefix, so "patch" counts as "p" and unknown words sort first.
func compareSpecialForms(form1, form2 string) int {
	return sign(int64(specialFormOrder(form1)), int64(specialFormOrder(form2)))
}

func specialFormOrder(form string) int {
	for _, special := range specialForms {
		if strings.HasPrefix(form, special.name) {
			return special.order
		}
	}
	return -1
}

// strtol reads the leading decimal digits and saturates like C's strtol.
func strtol(s string) int64 {
	var n int64
	for i := 0; i < len(s) && isDigit(s[i]); i++ {
		digit := int64(s[i] - '0')
		if n > (math.MaxInt64-digit)/10 {
			return math.MaxInt64
		}
		n = n*10 + digit
	}
	return n
}

func sign(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func firstByte(s string) byte {
	if s == "" {
		return 0
	}
	return s[0]
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isNonDigit(c byte) bool { return !isDigit(c) && c != '.' }

func isAlnum(c byte) bool {
	return isDigit(c) || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
