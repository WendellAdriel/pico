package jsonschema

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// URI patterns from the library's UriValidator. PCRE's $ without the D modifier also matches before a final
// newline, hence the \n?.
var (
	hierarchicalURI = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9+\-.]*)://(?:([^:@/?#]+)(?::([^@/?#]*))?@)?([a-zA-Z0-9._~-]+|\[[a-fA-F0-9:.]+\])(?::(\d{1,5}))?(/[a-zA-Z0-9._~!$&'()*+,;=:@/%-]*)*(\?([^#]*))?(#(.*))?\n?\z`)
	mailtoAddress   = regexp.MustCompile(`^[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}$`)
	newsGroup       = regexp.MustCompile(`^[a-zA-Z0-9]+(\.[a-zA-Z0-9]+)*$`)
	telNumber       = regexp.MustCompile(`^\+?[0-9.\-() ]+$`)
)

// validURI is UriValidator::isValid.
func validURI(uri string) bool {
	if m := hierarchicalURI.FindStringSubmatch(uri); m != nil {
		if strings.Contains(m[4], "..") {
			return false
		}
		if m[5] != "" && m[5] != "0" {
			if port, _ := strconv.Atoi(m[5]); port < 1 || port > 65535 {
				return false
			}
		}
		return true
	}
	scheme, rest, ok := strings.Cut(uri, ":")
	if !ok {
		return false
	}
	scheme = strings.ToLower(scheme)
	switch scheme {
	case "mailto", "data", "urn", "news", "tel", "file":
	default:
		return false
	}
	rest = strings.TrimSuffix(rest, "\n")
	if rest == "" || strings.Contains(rest, "\n") {
		return false
	}
	switch scheme {
	case "mailto":
		return mailtoAddress.MatchString(rest)
	case "news":
		return newsGroup.MatchString(rest)
	case "tel":
		return telNumber.MatchString(rest)
	}
	return true
}

// IP literal forms of PHP's FILTER_VALIDATE_EMAIL pattern, without the lookaheads that validEmail checks.
const (
	hexGroup = `[a-fA-F0-9]{1,4}`
	ipv6Tag  = `\[[iI][pP][vV]6:`
	ipv4     = `(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])){3}`
)

var (
	ipv6Full           = regexp.MustCompile(`^` + ipv6Tag + hexGroup + `(?::` + hexGroup + `){7}\]$`)
	ipv6Compressed     = regexp.MustCompile(`^` + ipv6Tag + `(?:` + hexGroup + `(?::` + hexGroup + `){0,5})?::(?:` + hexGroup + `(?::` + hexGroup + `){0,5})?\]$`)
	ipv4Literal        = regexp.MustCompile(`^\[` + ipv4 + `\]$`)
	ipv6Mapped         = regexp.MustCompile(`^` + ipv6Tag + hexGroup + `(?::` + hexGroup + `){5}:` + ipv4 + `\]$`)
	ipv6MappedCompress = regexp.MustCompile(`^` + ipv6Tag + `(?:` + hexGroup + `(?::` + hexGroup + `){0,3})?::(?:` + hexGroup + `(?::` + hexGroup + `){0,3}:)?` + ipv4 + `\]$`)
)

// validEmail is PHP's filter_var with FILTER_VALIDATE_EMAIL and FILTER_FLAG_EMAIL_UNICODE. Its pattern uses
// lookaheads, so the parts Go's regexp cannot express are checked by hand.
func validEmail(email string) bool {
	if len(email) > 320 {
		return false
	}
	runes := []rune(email)
	if maxTokens(runes, 255) {
		return false
	}
	at, ok := localPartEnd(runes)
	if !ok {
		return false
	}
	domain := string(runes[at+1:])
	if strings.HasPrefix(domain, "[") {
		return validIPLiteral(domain)
	}
	return validDomainName(runes[at+1:])
}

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
func localPartEnd(runes []rune) (int, bool) {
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
				if !quotedChar(runes[i]) {
					return 0, false
				}
				i++
			}
			if i >= len(runes) {
				return 0, false
			}
			i++
		case i < len(runes) && atomChar(runes[i]):
			for i < len(runes) && atomChar(runes[i]) {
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

func atomChar(r rune) bool {
	switch {
	case r == 0x21, r >= 0x23 && r <= 0x27, r == 0x2A, r == 0x2B, r == 0x2D, r >= 0x2F && r <= 0x39, r == 0x3D,
		r == 0x3F, r >= 0x41 && r <= 0x5A, r >= 0x5E && r <= 0x7E:
		return true
	}
	return r > 0x7F && (unicode.IsLetter(r) || unicode.IsNumber(r))
}

func quotedChar(r rune) bool {
	switch {
	case r >= 0x01 && r <= 0x08, r == 0x0B, r == 0x0C, r >= 0x0E && r <= 0x1F, r == 0x21, r >= 0x23 && r <= 0x5B,
		r >= 0x5D && r <= 0x7F:
		return true
	}
	return r > 0x7F && (unicode.IsLetter(r) || unicode.IsNumber(r))
}

// domainLetter is [a-z] under the pattern's caseless Unicode matching, which adds the Kelvin sign and long s.
func domainLetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == 0x212A || r == 0x17F
}

func domainAlnum(r rune) bool {
	return domainLetter(r) || (r >= '0' && r <= '9')
}

// validDomainName checks the host-name branch: labels of letters, digits and inner hyphens, a final label
// that starts with a letter, and no run of 64 or more characters without a dot.
func validDomainName(domain []rune) bool {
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
	labels := strings.Split(string(domain), ".")
	if len(labels) < 2 {
		return false
	}
	for i, label := range labels {
		runes := []rune(label)
		if len(runes) == 0 || !domainAlnum(runes[0]) || !domainAlnum(runes[len(runes)-1]) {
			return false
		}
		if i == len(labels)-1 && !domainLetter(runes[0]) {
			return false
		}
		for _, r := range runes {
			if r != '-' && !domainAlnum(r) {
				return false
			}
		}
	}
	return true
}

func validIPLiteral(domain string) bool {
	if !utf8.ValidString(domain) || strings.Contains(domain, "\n") {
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
