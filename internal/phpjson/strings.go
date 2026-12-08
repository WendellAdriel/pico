package phpjson

import "strings"

// TrimSet is what PHP's trim removes by default: space, tab, newline, carriage return, NUL and
// vertical tab, but not form feed.
const TrimSet = " \t\n\r\x00\v"

// numericSpace is the whitespace PHP 8's is_numeric allows around a number, form feed included.
const numericSpace = " \t\n\r\v\f"

// IsNumeric is PHP 8's is_numeric for a string: optional surrounding whitespace around an integer
// or decimal number with an optional exponent.
func IsNumeric(s string) bool {
	_, ok := Numeric(s)
	return ok
}

// Numeric returns the number in a PHP numeric string, without the whitespace around it.
func Numeric(s string) (string, bool) {
	trimmed := strings.Trim(s, numericSpace)
	if trimmed == "" {
		return "", false
	}
	i := 0
	if trimmed[0] == '+' || trimmed[0] == '-' {
		i++
	}
	digits := 0
	for i < len(trimmed) && isDigit(trimmed[i]) {
		i++
		digits++
	}
	if i < len(trimmed) && trimmed[i] == '.' {
		i++
		for i < len(trimmed) && isDigit(trimmed[i]) {
			i++
			digits++
		}
	}
	if digits == 0 {
		return "", false
	}
	if i < len(trimmed) && (trimmed[i] == 'e' || trimmed[i] == 'E') {
		j := i + 1
		if j < len(trimmed) && (trimmed[j] == '+' || trimmed[j] == '-') {
			j++
		}
		start := j
		for j < len(trimmed) && isDigit(trimmed[j]) {
			j++
		}
		if j > start {
			i = j
		}
	}
	if i != len(trimmed) {
		return "", false
	}
	return trimmed, true
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

// Lower is PHP 8's strtolower: it changes the ASCII letters A to Z byte by byte and leaves every
// other byte, invalid UTF-8 included, as it is.
func Lower(s string) string {
	for i := 0; i < len(s); i++ {
		if c := s[i]; 'A' <= c && c <= 'Z' {
			b := []byte(s)
			for j := i; j < len(b); j++ {
				if 'A' <= b[j] && b[j] <= 'Z' {
					b[j] += 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}

// Deref is a nullable string as PHP prints it: "" for null.
func Deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// Nullable is a nullable string as a PHP value: nil for null.
func Nullable(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}
