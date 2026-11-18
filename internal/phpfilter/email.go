// Package phpfilter ports the PHP filter_var validators Composer relies on.
package phpfilter

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
)

// IP literal forms of PHP's FILTER_VALIDATE_EMAIL pattern, without the lookaheads that validEmail checks.
const (
	hexGroup = `[a-fA-F0-9]{1,4}`
	ipv6Tag  = `\[[iI][pP][vV]6:`
	ipv4     = `(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])){3}`
)

var (
	ipv6Full           = lazyregexp.New(`^` + ipv6Tag + hexGroup + `(?::` + hexGroup + `){7}\]$`)
	ipv6Compressed     = lazyregexp.New(`^` + ipv6Tag + `(?:` + hexGroup + `(?::` + hexGroup + `){0,5})?::(?:` + hexGroup + `(?::` + hexGroup + `){0,5})?\]$`)
	ipv4Literal        = lazyregexp.New(`^\[` + ipv4 + `\]$`)
	ipv6Mapped         = lazyregexp.New(`^` + ipv6Tag + hexGroup + `(?::` + hexGroup + `){5}:` + ipv4 + `\]$`)
	ipv6MappedCompress = lazyregexp.New(`^` + ipv6Tag + `(?:` + hexGroup + `(?::` + hexGroup + `){0,3})?::(?:` + hexGroup + `(?::` + hexGroup + `){0,3}:)?` + ipv4 + `\]$`)
)

// ValidEmail is PHP's filter_var with FILTER_VALIDATE_EMAIL, and with FILTER_FLAG_EMAIL_UNICODE when
// unicode is set. Its pattern uses lookaheads, so the parts Go's regexp cannot express are checked by hand.
// Without the flag PHP matches bytes, so each byte stands for one character.
func ValidEmail(email string, unicode bool) bool {
	if len(email) > 320 {
		return false
	}
	if unicode && !utf8.ValidString(email) {
		return false
	}
	var runes []rune
	if unicode {
		runes = []rune(email)
	} else {
		runes = make([]rune, len(email))
		for i := range len(email) {
			runes[i] = rune(email[i])
		}
	}
	e := emailRules{unicode}
	if maxTokens(runes, 255) {
		return false
	}
	at, ok := e.localPartEnd(runes)
	if !ok {
		return false
	}
	if at+1 < len(runes) && runes[at+1] == '[' {
		offset := at + 1
		if unicode {
			offset = len(string(runes[:at+1]))
		}
		return validIPLiteral(email[offset:])
	}
	return e.validDomainName(runes[at+1:])
}

// emailRules holds what changes with FILTER_FLAG_EMAIL_UNICODE: letters and digits beyond ASCII in the
// local part, and caseless Unicode matching that folds the Kelvin sign and long s into k and s.
type emailRules struct{ unicode bool }

// maxTokens checks the pattern's two leading lookaheads: the address must not split into limit or more
// quoted-pair tokens, and its local part into 65 or more.
func maxTokens(runes []rune, limit int) bool {
	best := make([]int, len(runes)+1)
	for i := range best {
		best[i] = -1
	}
	best[0] = 0
	for i := range runes {
		if best[i] < 0 {
			continue
		}
		for _, end := range tokenEnds(runes, i) {
			best[end] = max(best[end], best[i]+1)
		}
	}
	for i, count := range best {
		if count >= limit || (count >= 65 && i < len(runes) && runes[i] == '@') {
			return true
		}
	}
	return false
}

// tokenEnds lists where (?:\x22?\x5C[\x00-\x7E]\x22?)|(?:\x22?[^\x5C\x22]\x22?) can end from start.
func tokenEnds(runes []rune, start int) []int {
	var ends []int
	for _, quoted := range []bool{false, true} {
		i := start
		if quoted {
			if i >= len(runes) || runes[i] != '"' {
				continue
			}
			i++
		}
		if i >= len(runes) {
			continue
		}
		var core int
		switch {
		case runes[i] == '\\' && i+1 < len(runes) && runes[i+1] <= 0x7E:
			core = i + 2
		case runes[i] != '\\' && runes[i] != '"':
			core = i + 1
		default:
			continue
		}
		ends = append(ends, core)
		if core < len(runes) && runes[core] == '"' {
			ends = append(ends, core+1)
		}
	}
	return ends
}

// localPartEnd parses dot-separated atoms or quoted strings and returns the index of the @ after them.
func (e emailRules) localPartEnd(runes []rune) (int, bool) {
	i := 0
	for {
		switch {
		case i < len(runes) && runes[i] == '"':
			i++
			for i < len(runes) && runes[i] != '"' {
				if runes[i] == '\\' {
					if i+1 >= len(runes) || runes[i+1] > 0x7F {
						return 0, false
					}
					i += 2
					continue
				}
				if !e.quotedChar(runes[i]) {
					return 0, false
				}
				i++
			}
			if i >= len(runes) {
				return 0, false
			}
			i++
		case i < len(runes) && e.atomChar(runes[i]):
			for i < len(runes) && e.atomChar(runes[i]) {
				i++
			}
		default:
			return 0, false
		}
		if i < len(runes) && runes[i] == '.' {
			i++
			continue
		}
		return i, i < len(runes) && runes[i] == '@'
	}
}

func (e emailRules) atomChar(r rune) bool {
	switch {
	case r == 0x21, r >= 0x23 && r <= 0x27, r == 0x2A, r == 0x2B, r == 0x2D, r >= 0x2F && r <= 0x39, r == 0x3D,
		r == 0x3F, r >= 0x41 && r <= 0x5A, r >= 0x5E && r <= 0x7E:
		return true
	}
	return e.unicode && r > 0x7F && (unicode.IsLetter(r) || unicode.IsNumber(r))
}

func (e emailRules) quotedChar(r rune) bool {
	switch {
	case r >= 0x01 && r <= 0x08, r == 0x0B, r == 0x0C, r >= 0x0E && r <= 0x1F, r == 0x21, r >= 0x23 && r <= 0x5B,
		r >= 0x5D && r <= 0x7F:
		return true
	}
	return e.unicode && r > 0x7F && (unicode.IsLetter(r) || unicode.IsNumber(r))
}

// domainLetter is [a-z] under the pattern's caseless Unicode matching, which adds the Kelvin sign and long s.
func (e emailRules) domainLetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || e.unicode && (r == 0x212A || r == 0x17F)
}

func (e emailRules) domainAlnum(r rune) bool {
	return e.domainLetter(r) || (r >= '0' && r <= '9')
}

// validDomainName checks the host-name branch: labels of letters, digits and inner hyphens, a final label
// that starts with a letter, and no run of 64 or more characters without a dot.
func (e emailRules) validDomainName(domain []rune) bool {
	run := 0
	for _, r := range domain {
		if r == '.' {
			run = 0
			continue
		}
		if run++; run >= 64 {
			return false
		}
	}
	labels := splitRunes(domain, '.')
	if len(labels) < 2 {
		return false
	}
	for i, runes := range labels {
		if len(runes) == 0 || !e.domainAlnum(runes[0]) || !e.domainAlnum(runes[len(runes)-1]) {
			return false
		}
		if i == len(labels)-1 && !e.domainLetter(runes[0]) {
			return false
		}
		for _, r := range runes {
			if r != '-' && !e.domainAlnum(r) {
				return false
			}
		}
	}
	return true
}

func validIPLiteral(domain string) bool {
	if strings.Contains(domain, "\n") {
		return false
	}
	if ipv6Full.MatchString(domain) {
		return true
	}
	isIPv6 := len(domain) > 6 && strings.EqualFold(domain[1:6], "IPv6:")
	if isIPv6 && hexBefore(domain[6:], ":]") < 7 && ipv6Compressed.MatchString(domain) {
		return true
	}
	if ipv4Literal.MatchString(domain) || ipv6Mapped.MatchString(domain) {
		return true
	}
	return isIPv6 && hexBefore(domain[6:], ":") < 5 && ipv6MappedCompress.MatchString(domain)
}

// hexBefore counts hex digits followed by one of the given characters, as the IPv6 lookaheads do.
func hexBefore(s, followers string) int {
	count := 0
	for i := 0; i+1 < len(s); i++ {
		c := s[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if isHex && strings.IndexByte(followers, s[i+1]) >= 0 {
			count++
			i++
		}
	}
	return count
}

func splitRunes(runes []rune, sep rune) [][]rune {
	var parts [][]rune
	start := 0
	for i, r := range runes {
		if r == sep {
			parts = append(parts, runes[start:i])
			start = i + 1
		}
	}
	return append(parts, runes[start:])
}
