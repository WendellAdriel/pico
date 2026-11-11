package phpurl

import "strings"

const hexDigits = "0123456789ABCDEF"

// RawURLEncode is PHP's rawurlencode: every byte except letters, digits and -_.~ as %XX.
func RawURLEncode(s string) string { return encode(s, "-_.~", false) }

// URLEncode is PHP's urlencode: as rawurlencode, but with spaces as + and ~ encoded.
func URLEncode(s string) string { return encode(s, "-_.", true) }

func encode(s, safe string, plusSpace bool) string {
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.IndexByte(safe, c) >= 0 {
			b.WriteByte(c)
			continue
		}
		if c == ' ' && plusSpace {
			b.WriteByte('+')
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hexDigits[c>>4])
		b.WriteByte(hexDigits[c&15])
	}
	return b.String()
}

// RawURLDecode is PHP's rawurldecode: %XX sequences decoded, anything else kept as is.
func RawURLDecode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]) {
			b.WriteByte(unhex(s[i+1])<<4 | unhex(s[i+2]))
			i += 2
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

func unhex(c byte) byte {
	switch {
	case c <= '9':
		return c - '0'
	case c <= 'F':
		return c - 'A' + 10
	}
	return c - 'a' + 10
}
