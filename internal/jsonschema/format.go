package jsonschema

import (
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
)

// URI patterns from the library's UriValidator. PCRE's $ without the D modifier also matches before a final
// newline, hence the \n?.
var (
	hierarchicalURI = lazyregexp.New(`^([a-zA-Z][a-zA-Z0-9+\-.]*)://(?:([^:@/?#]+)(?::([^@/?#]*))?@)?([a-zA-Z0-9._~-]+|\[[a-fA-F0-9:.]+\])(?::(\d{1,5}))?(/[a-zA-Z0-9._~!$&'()*+,;=:@/%-]*)*(\?([^#]*))?(#(.*))?\n?\z`)
	mailtoAddress   = lazyregexp.New(`^[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}$`)
	newsGroup       = lazyregexp.New(`^[a-zA-Z0-9]+(\.[a-zA-Z0-9]+)*$`)
	telNumber       = lazyregexp.New(`^\+?[0-9.\-() ]+$`)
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
