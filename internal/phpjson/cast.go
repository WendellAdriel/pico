package phpjson

import (
	"math"
	"strconv"
	"strings"
)

// ToInt is PHP 8's (int) cast. A string uses its leading number, and saturates when that is out of range.
func ToInt(v any) int64 {
	switch v := v.(type) {
	case bool:
		if v {
			return 1
		}
	case int64:
		return v
	case float64:
		return floatToInt(v)
	case string:
		return stringToInt(v)
	case *Array:
		if v.Len() > 0 {
			return 1
		}
	}
	return 0
}

// ToFloat is PHP's (float) cast of a string: its leading number, or 0.
func ToFloat(s string) float64 {
	number, _ := leadingNumber(s)
	f, _ := strconv.ParseFloat(number, 64)
	return f
}

func stringToInt(s string) int64 {
	number, integer := leadingNumber(s)
	if integer {
		if n, err := strconv.ParseInt(number, 10, 64); err == nil {
			return n
		}
	}
	f, _ := strconv.ParseFloat(number, 64)
	switch {
	case math.IsInf(f, 0) || math.IsNaN(f):
		return 0
	case f >= 0x1p63:
		return math.MaxInt64
	case f < -0x1p63:
		return math.MinInt64
	}
	return int64(f)
}

// leadingNumber returns the numeric prefix PHP reads from s, after leading whitespace, and whether it is
// an integer. It is "0" when s does not start with a number.
func leadingNumber(s string) (number string, integer bool) {
	s = strings.TrimLeft(s, " \t\n\r\v\f")
	end := 0
	if end < len(s) && (s[end] == '+' || s[end] == '-') {
		end++
	}
	digits := countDigits(s[end:])
	end += digits
	integer = true
	if end < len(s) && s[end] == '.' {
		fraction := countDigits(s[end+1:])
		if digits+fraction > 0 {
			end += 1 + fraction
			digits += fraction
			integer = false
		}
	}
	if digits == 0 {
		return "0", true
	}
	if end < len(s) && (s[end] == 'e' || s[end] == 'E') {
		exp := end + 1
		if exp < len(s) && (s[exp] == '+' || s[exp] == '-') {
			exp++
		}
		if n := countDigits(s[exp:]); n > 0 {
			end = exp + n
			integer = false
		}
	}
	return s[:end], integer
}

func countDigits(s string) int {
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	return n
}

// floatToInt is PHP's float to int cast on 64-bit platforms: NaN and infinity become 0, and out-of-range
// values wrap modulo 2^64.
func floatToInt(f float64) int64 {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	if f >= -0x1p63 && f < 0x1p63 {
		return int64(f)
	}
	wrapped := math.Mod(f, 0x1p64)
	if wrapped < 0 {
		wrapped += 0x1p64
	}
	if wrapped >= 0x1p63 {
		wrapped -= 0x1p64
	}
	return int64(wrapped)
}
