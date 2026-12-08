package phpfilter

import (
	"net/netip"
	"strconv"
	"strings"
)

// Int is filter_var with FILTER_VALIDATE_INT and a range.
func Int(s string, lo, hi int64) (int64, bool) {
	s = strings.Trim(s, " \t\r\v\n")
	digits := strings.TrimLeft(s, "+-")
	if len(s)-len(digits) > 1 || digits == "" || (digits[0] == '0' && len(digits) > 1) {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < lo || n > hi {
		return 0, false
	}
	return n, true
}

// IP is filter_var with FILTER_VALIDATE_IP.
func IP(s string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(s)
	if err != nil || addr.Zone() != "" {
		return netip.Addr{}, false
	}
	return addr, true
}
