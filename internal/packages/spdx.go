package packages

import (
	_ "embed"
	"encoding/json"
	"strings"
	"sync"
	"unicode"
)

// The SPDX lists come from composer/spdx-licenses 1.6.0, the version Composer 2.11.2 bundles.
var (
	//go:embed spdx/spdx-licenses.json
	spdxLicensesJSON []byte
	//go:embed spdx/spdx-exceptions.json
	spdxExceptionsJSON []byte
)

// SPDXLicense is one entry of the SPDX license list.
type SPDXLicense struct {
	Identifier, Name        string
	OSIApproved, Deprecated bool
}

type spdxLists struct {
	licenses   map[string]SPDXLicense
	exceptions map[string]bool
	// licenseIDs and exceptionIDs are the lower-cased identifiers the expression grammar accepts.
	licenseIDs, exceptionIDs []string
}

var loadSPDX = sync.OnceValue(func() *spdxLists {
	var licenses map[string][3]any
	var exceptions map[string][1]string
	if err := json.Unmarshal(spdxLicensesJSON, &licenses); err != nil {
		panic("packages: embedded spdx-licenses.json: " + err.Error())
	}
	if err := json.Unmarshal(spdxExceptionsJSON, &exceptions); err != nil {
		panic("packages: embedded spdx-exceptions.json: " + err.Error())
	}
	lists := &spdxLists{licenses: map[string]SPDXLicense{}, exceptions: map[string]bool{}}
	for id, entry := range licenses {
		name, _ := entry[0].(string)
		osi, _ := entry[1].(bool)
		deprecated, _ := entry[2].(bool)
		key := strings.ToLower(id)
		lists.licenses[key] = SPDXLicense{Identifier: id, Name: name, OSIApproved: osi, Deprecated: deprecated}
		lists.licenseIDs = append(lists.licenseIDs, key)
	}
	for id := range exceptions {
		key := strings.ToLower(id)
		lists.exceptions[key] = true
		lists.exceptionIDs = append(lists.exceptionIDs, key)
	}
	return lists
})

// SPDXLicenseByIdentifier is SpdxLicenses::getLicenseByIdentifier, without regard to case.
func SPDXLicenseByIdentifier(identifier string) (SPDXLicense, bool) {
	license, ok := loadSPDX().licenses[strings.ToLower(identifier)]
	return license, ok
}

// ValidSPDXLicense is SpdxLicenses::validate for a string: a listed identifier, NONE, NOASSERTION, or an
// SPDX license expression.
func ValidSPDXLicense(license string) bool {
	lists := loadSPDX()
	if _, ok := lists.licenses[strings.ToLower(license)]; ok {
		return true
	}
	m := &spdxMatcher{s: license, lists: lists, compounds: map[int][]int{}}
	ends := append(m.keyword(0, "none"), m.keyword(0, "noassertion")...)
	ends = append(ends, m.compound(0)...)
	n := len(license)
	for _, end := range ends {
		// PCRE's $ also matches before a final newline.
		if end == n || end == n-1 && license[n-1] == '\n' {
			return true
		}
	}
	return false
}

// spdxMatcher runs SpdxLicenses' recursive PCRE pattern, which Go's regexp cannot express. Each method
// returns every position where its rule can end when it starts at i, which is what PCRE2's backtracking
// into recursion explores. The pattern has neither the u nor a locale flag, so it reads bytes, folds ASCII
// case only, and reads bytes above 127 as Latin-1 for \pL and \pN.
type spdxMatcher struct {
	s         string
	lists     *spdxLists
	compounds map[int][]int
}

// compound is compound_head, optionally followed by AND or OR and another compound expression.
func (m *spdxMatcher) compound(i int) []int {
	if ends, ok := m.compounds[i]; ok {
		return ends
	}
	var ends []int
	for _, end := range m.head(i) {
		ends = append(ends, end)
		for _, operator := range []string{"and", "or"} {
			for _, next := range m.operand(end, operator) {
				ends = append(ends, m.compound(next)...)
			}
		}
	}
	m.compounds[i] = ends
	return ends
}

// head is a simple expression with an optional WITH exception, or a parenthesized compound expression.
func (m *spdxMatcher) head(i int) []int {
	if i < len(m.s) && m.s[i] == '(' {
		var ends []int
		for _, end := range m.compound(m.spaces(i + 1)) {
			if closing := m.spaces(end); closing < len(m.s) && m.s[closing] == ')' {
				ends = append(ends, closing+1)
			}
		}
		return ends
	}
	var ends []int
	for _, end := range m.simple(i) {
		ends = append(ends, end)
		for _, next := range m.operand(end, "with") {
			ends = append(ends, m.listed(next, m.lists.exceptionIDs)...)
		}
	}
	return ends
}

// operand is the position after whitespace, the keyword and more whitespace, or none.
func (m *spdxMatcher) operand(i int, keyword string) []int {
	start := m.spaces(i)
	if start == i {
		return nil
	}
	var next []int
	for _, end := range m.keyword(start, keyword) {
		if after := m.spaces(end); after > end {
			next = append(next, after)
		}
	}
	return next
}

// simple is a listed license, optionally with +, or a license reference.
func (m *spdxMatcher) simple(i int) []int {
	var ends []int
	for _, end := range m.listed(i, m.lists.licenseIDs) {
		ends = append(ends, end)
		if end < len(m.s) && m.s[end] == '+' {
			ends = append(ends, end+1)
		}
	}
	return append(ends, m.licenseRef(i)...)
}

// licenseRef is [DocumentRef-idstring:]LicenseRef-idstring.
func (m *spdxMatcher) licenseRef(i int) []int {
	starts := []int{i}
	for _, prefix := range m.keyword(i, "documentref-") {
		for _, end := range m.idstring(prefix) {
			if end < len(m.s) && m.s[end] == ':' {
				starts = append(starts, end+1)
			}
		}
	}
	var ends []int
	for _, start := range starts {
		for _, prefix := range m.keyword(start, "licenseref-") {
			ends = append(ends, m.idstring(prefix)...)
		}
	}
	return ends
}

func (m *spdxMatcher) listed(i int, ids []string) []int {
	var ends []int
	for _, id := range ids {
		ends = append(ends, m.keyword(i, id)...)
	}
	return ends
}

// keyword matches word, which is lower-case, without regard to ASCII case.
func (m *spdxMatcher) keyword(i int, word string) []int {
	if len(m.s)-i < len(word) {
		return nil
	}
	for j := range len(word) {
		if asciiLowerByte(m.s[i+j]) != word[j] {
			return nil
		}
	}
	return []int{i + len(word)}
}

// idstring is one or more letters, digits, dots and dashes.
func (m *spdxMatcher) idstring(i int) []int {
	var ends []int
	for j := i; j < len(m.s) && isIDByte(m.s[j]); j++ {
		ends = append(ends, j+1)
	}
	return ends
}

// spaces skips \s: space, tab, newline, vertical tab, form feed and carriage return.
func (m *spdxMatcher) spaces(i int) int {
	for i < len(m.s) && strings.IndexByte(" \t\n\v\f\r", m.s[i]) >= 0 {
		i++
	}
	return i
}

func isIDByte(b byte) bool {
	if b == '.' || b == '-' {
		return true
	}
	r := rune(b)
	return unicode.IsLetter(r) || unicode.IsNumber(r)
}

func asciiLowerByte(b byte) byte {
	if 'A' <= b && b <= 'Z' {
		return b + 'a' - 'A'
	}
	return b
}
