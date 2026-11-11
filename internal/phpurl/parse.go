// Package phpurl ports PHP's parse_url, which Composer uses for every URL decision. Go's net/url
// accepts and splits URLs differently, so code that follows Composer's checks uses this instead.
package phpurl

import (
	"strconv"
	"strings"
)

// URL holds the parts parse_url returns. A nil part is one PHP leaves out of its result.
type URL struct {
	Scheme   *string
	Host     *string
	Port     int
	HasPort  bool
	User     *string
	Pass     *string
	Path     *string
	Query    *string
	Fragment *string
}

// Parse returns the parts of s as PHP 8's parse_url does, or nil where PHP returns false.
func Parse(s string) *URL {
	u := &URL{}
	ue := len(s)
	start := 0

	e := strings.IndexByte(s, ':')
	switch {
	case e > 0:
		for p := 0; p < e; p++ {
			if isSchemeByte(s[p]) {
				continue
			}
			query := strings.IndexAny(s, "?#")
			if query < 0 {
				query = ue
			}
			switch {
			case e+1 < ue && e < query:
				return u.parsePort(s, start, e)
			case ue > 1 && s[0] == '/' && s[1] == '/':
				return u.parseHost(s, 2)
			default:
				return u.justPath(s, start)
			}
		}
		if e+1 == ue {
			u.Scheme = part(s[:e])
			return u
		}
		if s[e+1] != '/' {
			p := e + 1
			for p < ue && isDigit(s[p]) {
				p++
			}
			if (p == ue || s[p] == '/') && p-e < 7 {
				return u.parsePort(s, start, e)
			}
			u.Scheme = part(s[:e])
			return u.justPath(s, e+1)
		}
		u.Scheme = part(s[:e])
		if e+2 < ue && s[e+2] == '/' {
			start = e + 3
			if strings.EqualFold(*u.Scheme, "file") && e+3 < ue && s[e+3] == '/' {
				if e+5 < ue && s[e+5] == ':' {
					start = e + 4
				}
				return u.justPath(s, start)
			}
			return u.parseHost(s, start)
		}
		return u.justPath(s, e+1)
	case e == 0:
		return u.parsePort(s, start, e)
	case ue > 1 && s[0] == '/' && s[1] == '/':
		return u.parseHost(s, 2)
	default:
		return u.justPath(s, start)
	}
}

// parsePort handles text that looks like host:port without a scheme, such as a.com:80.
func (u *URL) parsePort(s string, start, colon int) *URL {
	ue := len(s)
	p := colon + 1
	pp := p
	for pp < ue && pp-p < 6 && isDigit(s[pp]) {
		pp++
	}
	switch {
	case pp-p > 0 && pp-p < 6 && (pp == ue || s[pp] == '/'):
		port, _ := strconv.Atoi(s[p:pp])
		if port > 65535 {
			return nil
		}
		u.Port, u.HasPort = port, true
		if start+1 < ue && s[start] == '/' && s[start+1] == '/' {
			start += 2
		}
	case p == pp && pp == ue:
		return nil
	case start+1 < ue && s[start] == '/' && s[start+1] == '/':
		start += 2
	default:
		return u.justPath(s, start)
	}
	return u.parseHost(s, start)
}

func (u *URL) parseHost(s string, start int) *URL {
	ue := len(s)
	e := start + strings.IndexAny(s[start:], "/?#")
	if e < start {
		e = ue
	}
	if at := strings.LastIndexByte(s[start:e], '@'); at >= 0 {
		at += start
		if colon := strings.IndexByte(s[start:at], ':'); colon >= 0 {
			u.User = part(s[start : start+colon])
			u.Pass = part(s[start+colon+1 : at])
		} else {
			u.User = part(s[start:at])
		}
		start = at + 1
	}

	p := e
	if start >= ue || s[start] != '[' || s[e-1] != ']' {
		if colon := strings.LastIndexByte(s[start:e], ':'); colon >= 0 {
			p = start + colon
			if !u.HasPort {
				digits := s[p+1 : e]
				if len(digits) > 5 {
					return nil
				}
				if digits != "" {
					port, ok := strtol(digits)
					if !ok || port < 0 || port > 65535 {
						return nil
					}
					u.Port, u.HasPort = int(port), true
				}
			}
		}
	}
	if p-start < 1 {
		return nil
	}
	u.Host = part(s[start:p])
	if e == ue {
		return u
	}
	return u.justPath(s, e)
}

func (u *URL) justPath(s string, start int) *URL {
	ue := len(s)
	e := ue
	if hash := strings.IndexByte(s[start:e], '#'); hash >= 0 {
		hash += start
		u.Fragment = part(s[hash+1 : e])
		e = hash
	}
	if question := strings.IndexByte(s[start:e], '?'); question >= 0 {
		question += start
		u.Query = part(s[question+1 : e])
		e = question
	}
	if start < e || start == ue {
		u.Path = part(s[start:e])
	}
	return u
}

// strtol reads a leading base-10 number the way C's strtol does, reporting whether it read any digits.
func strtol(s string) (int64, bool) {
	i := 0
	for i < len(s) && (s[i] == ' ' || (s[i] >= '\t' && s[i] <= '\r')) {
		i++
	}
	negative := false
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		negative = s[i] == '-'
		i++
	}
	digits := i
	var n int64
	for i < len(s) && isDigit(s[i]) {
		n = n*10 + int64(s[i]-'0')
		i++
	}
	if i == digits {
		return 0, false
	}
	if negative {
		n = -n
	}
	return n, true
}

// part copies a URL part, replacing control characters with underscores as PHP does.
func part(s string) *string {
	b := []byte(s)
	for i, c := range b {
		if c < 0x20 || c == 0x7f {
			b[i] = '_'
		}
	}
	out := string(b)
	return &out
}

func isSchemeByte(c byte) bool {
	return isDigit(c) || (c|0x20 >= 'a' && c|0x20 <= 'z') || c == '+' || c == '.' || c == '-'
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}
