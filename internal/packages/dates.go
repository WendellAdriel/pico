package packages

import (
	"strconv"
	"time"
)

// dateLayouts are the date formats Pico reads from package data: RFC 3339 as Composer and Packagist
// write it, and the shorter forms authors put in composer.json. PHP's DateTime reads more.
var dateLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02T15:04:05.999999999-0700",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05.999999999-0700",
	"2006-01-02 15:04:05.999999999 -0700",
	// Go would read any other zone abbreviation as UTC, so those dates are dropped instead.
	"2006-01-02 15:04:05.999999999 UTC",
	"2006-01-02 15:04:05.999999999 GMT",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02 15:04",
	"2006-01-02",
}

// ParseDate is Package::getReleaseDate's parse: digits are a Unix timestamp, anything else a date in UTC
// unless it names a zone. It returns nil for a date it cannot read, as Composer drops those.
func ParseDate(raw string) *time.Time {
	if isDigits(raw) {
		seconds, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return nil
		}
		t := time.Unix(seconds, 0).UTC()
		return &t
	}
	for _, layout := range dateLayouts {
		if t, err := time.ParseInLocation(layout, raw, time.UTC); err == nil {
			return &t
		}
	}
	return nil
}

// FormatDate is DATE_RFC3339, which writes UTC as +00:00.
func FormatDate(t time.Time) string {
	return t.Format("2006-01-02T15:04:05-07:00")
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
