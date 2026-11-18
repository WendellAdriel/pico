package version

import (
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// Error is a version or constraint that does not parse, PHP's UnexpectedValueException.
type Error struct{ Message string }

func (e *Error) Error() string { return e.Message }

func parseError(message string) error { return &Error{Message: message} }

// PCRE's \s, which also covers the vertical tab that RE2's \s leaves out.
const space = `\t\n\v\f\r `

const (
	modifier    = `[._-]?(?:(stable|beta|b|RC|alpha|a|patch|pl|p)((?:[.-]?\d+)*)?)?([.-]?dev)?`
	stabilities = `stable|RC|beta|alpha|dev`
	versionPart = `v?(\d+)(?:\.(\d+))?(?:\.(\d+))?(?:\.(\d+))?(?:` + modifier + `|\.([xX*][.-]?dev))(?:\+[^` + space + `]+)?`
)

var (
	refSuffix          = pcre(`#.+$`)
	stabilityModifier  = pcre(`(?i)` + modifier + `(?:\+.*)?$`)
	aliasPattern       = pcre(`^([^,` + space + `]+) +as +([^,` + space + `]+)$`)
	stabilityFlag      = pcre(`(?i)@(?:` + stabilities + `)$`)
	classicalVersion   = pcre(`(?i)^v?(\d{1,5})(\.\d+)?(\.\d+)?(\.\d+)?` + modifier + `$`)
	dateVersion        = pcre(`(?i)^v?(\d{4}(?:[.:-]?\d{2}){1,6}(?:[.:-]?\d{1,3}){0,2})` + modifier + `$`)
	devBranch          = pcre(`(?i)(.*?)[.-]?dev$`)
	numericAliasPrefix = pcre(`(?i)^((\d+\.)*\d+)(?:\.x)?-dev$`)
	numericBranch      = pcre(`(?i)^v?(\d+)(\.(?:\d+|[xX*]))?(\.(?:\d+|[xX*]))?(\.(?:\d+|[xX*]))?$`)
	orSeparator        = lazyregexp.New(`[` + space + `]*\|\|?[` + space + `]*`)
	constraintFlag     = pcre(`(?i)^([^,` + space + `]*?)@(` + stabilities + `)$`)
	constraintRef      = pcre(`(?i)^(dev-[^,` + space + `@]+?|[^,` + space + `@]+?\.x-dev)#.+$`)
	matchAllPattern    = pcre(`(?i)^(v)?[xX*](\.[xX*])*$`)
	tildeRange         = pcre(`(?i)^~>?` + versionPart + `$`)
	caretRange         = pcre(`(?i)^\^` + versionPart + `($)`)
	xRange             = pcre(`^v?(\d+)(?:\.(\d+))?(?:\.(\d+))?(?:\.[xX*])+$`)
	hyphenRange        = pcre(`(?i)^(?P<from>` + versionPart + `) +- +(?P<to>` + versionPart + `)($)`)
	basicComparator    = lazyregexp.New(`^(<>|!=|>=?|<=?|==?)?[` + space + `]*(.*)`)
	branchLike         = lazyregexp.New(`^[0-9a-zA-Z-./]+$`)
	stabilitySuffix    = pcre(`(?i)-` + modifier + `$`)
)

// pcreRegexp runs a pattern written for PCRE, whose "$" also matches before a final newline. The
// patterns only use "$" at their end, where the newline it lets through is never inside a group.
type pcreRegexp struct{ re *regexp.Regexp }

func pcre(pattern string) pcreRegexp {
	return pcreRegexp{regexp.MustCompile(strings.ReplaceAll(pattern, "$", `\n?$`))}
}

func (p pcreRegexp) find(s string) []string { return p.re.FindStringSubmatch(s) }

func (p pcreRegexp) matches(s string) bool { return p.re.MatchString(s) }

// ParseStability returns the stability of a version: stable, RC, beta, alpha or dev.
func ParseStability(version string) string {
	if isNumeric(version) {
		return "stable"
	}
	if m := refSuffix.re.FindStringIndex(version); m != nil {
		// The final newline PCRE's "$" stands before is not part of the match.
		newline := ""
		if strings.HasSuffix(version, "\n") {
			newline = "\n"
		}
		version = version[:m[0]] + newline
	}
	if strings.HasPrefix(version, "dev-") || strings.HasSuffix(version, "-dev") {
		return "dev"
	}

	m := stabilityModifier.find(strings.ToLower(version))
	if group(m, 3) != "" {
		return "dev"
	}
	switch group(m, 1) {
	case "beta", "b":
		return "beta"
	case "alpha", "a":
		return "alpha"
	case "rc":
		return "RC"
	}
	return "stable"
}

// NormalizeStability lowercases a stability name, keeping "RC" upper case.
func NormalizeStability(stability string) (string, error) {
	stability = strings.ToLower(stability)
	switch stability {
	case "stable", "beta", "alpha", "dev":
		return stability, nil
	case "rc":
		return "RC", nil
	}
	return "", parseError(`Invalid stability string "` + stability + `", expected one of stable, RC, beta, alpha or dev`)
}

// IsValid reports whether a version normalizes.
func IsValid(version string) bool {
	_, err := Normalize(version)
	return err == nil
}

// Normalize turns a version into Composer's four-part form, such as "1.2.0.0-beta1" or "dev-main".
func Normalize(version string) (string, error) {
	return NormalizeFull(version, "")
}

// NormalizeFull is Normalize with the full original string, such as "1.0 as 2.0", for error messages.
func NormalizeFull(version, fullVersion string) (string, error) {
	version = phpTrim(version)
	original := version
	if fullVersion == "" {
		fullVersion = version
	}

	if m := aliasPattern.find(version); m != nil {
		version = m[1]
	}
	if m := stabilityFlag.find(version); m != nil {
		version = version[:len(version)-len(m[0])]
	}
	if version == "master" || version == "trunk" || version == "default" {
		version = "dev-" + version
	}
	if hasPrefixFold(version, "dev-") {
		return "dev-" + version[4:], nil
	}
	if m := buildMetadata.FindStringSubmatch(version); m != nil {
		version = m[1]
	}

	index := 0
	var m []string
	if m = classicalVersion.find(version); m != nil {
		version = m[1] + orDefault(m[2], ".0") + orDefault(m[3], ".0") + orDefault(m[4], ".0")
		index = 5
	} else if m = dateVersion.find(version); m != nil {
		version = nonDigit.ReplaceAllString(m[1], ".")
		index = 2
	}
	if index > 0 {
		if m[index] != "" {
			if m[index] == "stable" {
				return version, nil
			}
			version += "-" + expandStability(m[index]) + strings.TrimLeft(m[index+1], ".-")
		}
		if m[index+2] != "" {
			version += "-dev"
		}
		return version, nil
	}

	if m := devBranch.find(version); m != nil {
		if normalized := NormalizeBranch(m[1]); !strings.Contains(normalized, "dev-") {
			return normalized, nil
		}
	}

	extra := ""
	if endsWithAlias(fullVersion, version) {
		extra = ` in "` + fullVersion + `", the alias must be an exact version`
	} else if startsWithAliasSource(fullVersion, version) {
		extra = ` in "` + fullVersion + `", the alias source must be an exact version, if it is a branch name you should prefix it with dev-`
	}
	return "", parseError(`Invalid version string "` + original + `"` + extra)
}

var stabilityNames = []string{"stable", "RC", "beta", "alpha", "dev"}

// endsWithAlias matches `{ +as +VERSION(?:@(?:stable|RC|beta|alpha|dev))?$}` without compiling the version
// into a regexp, since it may hold bytes that are not UTF-8.
func endsWithAlias(full, version string) bool {
	for _, end := range []string{full, strings.TrimSuffix(full, "\n")} {
		for _, flag := range append([]string{""}, stabilityNames...) {
			if flag != "" {
				flag = "@" + flag
			}
			before, ok := strings.CutSuffix(end, version+flag)
			if ok && endsWithAs(before) {
				return true
			}
		}
	}
	return false
}

// startsWithAliasSource matches `{^VERSION(?:@(?:stable|RC|beta|alpha|dev))? +as +}`.
func startsWithAliasSource(full, version string) bool {
	rest, ok := strings.CutPrefix(full, version)
	if !ok {
		return false
	}
	for _, flag := range append([]string{""}, stabilityNames...) {
		if flag != "" {
			flag = "@" + flag
		}
		if after, ok := strings.CutPrefix(rest, flag); ok && startsWithAs(after) {
			return true
		}
	}
	return false
}

func endsWithAs(s string) bool {
	trimmed := strings.TrimRight(s, " ")
	before, ok := strings.CutSuffix(trimmed, "as")
	return ok && len(trimmed) < len(s) && strings.HasSuffix(before, " ")
}

func startsWithAs(s string) bool {
	trimmed := strings.TrimLeft(s, " ")
	after, ok := strings.CutPrefix(trimmed, "as")
	return ok && len(trimmed) < len(s) && strings.HasPrefix(after, " ")
}

var (
	buildMetadata = lazyregexp.New(`^([^,` + space + `+]+)\+[^` + space + `]+$`)
	nonDigit      = lazyregexp.New(`\D`)
)

// ParseNumericAliasPrefix returns "1.2." for a numeric branch such as "1.2.x-dev", or false.
func ParseNumericAliasPrefix(branch string) (string, bool) {
	if m := numericAliasPrefix.find(branch); m != nil {
		return m[1] + ".", true
	}
	return "", false
}

// NormalizeBranch turns a branch name into a version: "1.x" becomes "1.9999999.9999999.9999999-dev", and
// any other name gets a "dev-" prefix.
func NormalizeBranch(name string) string {
	name = phpTrim(name)
	m := numericBranch.find(name)
	if m == nil {
		return "dev-" + name
	}
	var b strings.Builder
	for i := 1; i < 5; i++ {
		if m[i] == "" {
			b.WriteString(".x")
			continue
		}
		b.WriteString(strings.NewReplacer("*", "x", "X", "x").Replace(m[i]))
	}
	return strings.ReplaceAll(b.String(), "x", "9999999") + "-dev"
}

// DefaultBranchAlias is the version Composer gives the default branch.
const DefaultBranchAlias = "9999999-dev"

// NormalizeDefaultBranch maps dev-master, dev-default and dev-trunk to 9999999-dev.
func NormalizeDefaultBranch(name string) string {
	if name == "dev-master" || name == "dev-default" || name == "dev-trunk" {
		return DefaultBranchAlias
	}
	return name
}

var constraintCache sync.Map // string -> Constraint

// ParseConstraints parses a constraint string such as "^1.2 || >=2.0,<2.5". Results are cached per string
// for the whole run, as Composer's VersionParser does, so callers must not change them.
func ParseConstraints(constraints string) (Constraint, error) {
	if cached, ok := constraintCache.Load(constraints); ok {
		return cached.(Constraint), nil
	}
	parsed, err := parseConstraints(constraints)
	if err != nil {
		return nil, err
	}
	cached, _ := constraintCache.LoadOrStore(constraints, parsed)
	return cached.(Constraint), nil
}

func parseConstraints(constraints string) (Constraint, error) {
	var orGroups []Constraint
	for _, orConstraint := range orSeparator.Split(phpTrim(constraints), -1) {
		var objects []Constraint
		for _, andConstraint := range SplitAnd(orConstraint) {
			parsed, err := parseConstraint(andConstraint)
			if err != nil {
				return nil, err
			}
			objects = append(objects, parsed...)
		}
		if len(objects) == 1 {
			orGroups = append(orGroups, objects[0])
		} else {
			orGroups = append(orGroups, NewMulti(objects, true))
		}
	}
	parsed := Create(orGroups, false)
	parsed.SetPrettyString(constraints)
	return parsed, nil
}

// SplitAnd is the AND split parseConstraints and RootPackageLoader share,
// preg_split('{(?<!^|as|[=>< ,]) *(?<!-)[, ](?!-) *(?!,|as|$)}'), which RE2 cannot express.
func SplitAnd(s string) []string {
	var parts []string
	last := 0
	for start := last; start < len(s); start++ {
		end, ok := andSeparatorAt(s, start)
		if !ok {
			continue
		}
		parts = append(parts, s[last:start])
		last = end
		start = end - 1
	}
	return append(parts, s[last:])
}

func andSeparatorAt(s string, start int) (int, bool) {
	if start == 0 || strings.HasSuffix(s[:start], "as") || strings.IndexByte("=>< ,", s[start-1]) >= 0 {
		return 0, false
	}
	spaces := countSpaces(s, start)
	for n := spaces; n >= 0; n-- {
		separator := start + n
		if separator >= len(s) || s[separator-1] == '-' || (s[separator] != ',' && s[separator] != ' ') {
			continue
		}
		after := separator + 1
		if after < len(s) && s[after] == '-' {
			continue
		}
		for m := countSpaces(s, after); m >= 0; m-- {
			end := after + m
			rest := s[end:]
			if strings.HasPrefix(rest, ",") || strings.HasPrefix(rest, "as") || rest == "" || rest == "\n" {
				continue
			}
			return end, true
		}
	}
	return 0, false
}

func countSpaces(s string, from int) int {
	n := 0
	for from+n < len(s) && s[from+n] == ' ' {
		n++
	}
	return n
}

func parseConstraint(constraint string) ([]Constraint, error) {
	if m := aliasPattern.find(constraint); m != nil {
		constraint = m[1]
	}

	stability := ""
	if m := constraintFlag.find(constraint); m != nil {
		constraint = m[1]
		if constraint == "" {
			constraint = "*"
		}
		if m[2] != "stable" {
			stability = m[2]
		}
	}
	if m := constraintRef.find(constraint); m != nil {
		constraint = m[1]
	}

	if m := matchAllPattern.find(constraint); m != nil {
		if m[1] != "" || m[2] != "" {
			return []Constraint{NewSingle(OpGE, zeroVersion)}, nil
		}
		return []Constraint{&MatchAll{}}, nil
	}

	if m := tildeRange.find(constraint); m != nil {
		return tilde(constraint, m)
	}
	if m := caretRange.find(constraint); m != nil {
		return caret(constraint, m)
	}
	if m := xRange.find(constraint); m != nil {
		position := 1
		if m[3] != "" {
			position = 3
		} else if m[2] != "" {
			position = 2
		}
		low := manipulateVersion(m, position, 0) + "-dev"
		high := manipulateVersion(m, position, 1) + "-dev"
		if low == zeroVersion {
			return []Constraint{NewSingle(OpLT, high)}, nil
		}
		return []Constraint{NewSingle(OpGE, low), NewSingle(OpLT, high)}, nil
	}
	if m := hyphenRange.find(constraint); m != nil {
		return hyphen(m)
	}

	m := basicComparator.FindStringSubmatch(constraint)
	version, err := Normalize(m[2])
	if err != nil {
		// A known operator must be followed by a version, but a bare foobar-dev means dev-foobar.
		if !strings.HasSuffix(m[2], "-dev") || !branchLike.MatchString(m[2]) {
			return nil, parseError("Could not parse version constraint " + constraint + ": " + err.Error())
		}
		version, _ = Normalize("dev-" + m[2][:len(m[2])-4])
	}
	op := OpEQ
	if m[1] != "" {
		op, _ = ParseOp(m[1])
	}
	if op != OpEQ && stability != "" && ParseStability(version) == "stable" {
		version += "-" + stability
	} else if (op == OpLT || op == OpGE) && !stabilitySuffix.matches(m[2]) && !strings.HasPrefix(m[2], "dev-") {
		version += "-dev"
	}
	return []Constraint{NewSingle(op, version)}, nil
}

func tilde(constraint string, m []string) ([]Constraint, error) {
	if strings.HasPrefix(constraint, "~>") {
		return nil, parseError("Could not parse version constraint " + constraint + `: Invalid operator "~>", you probably meant to use the "~" operator`)
	}
	position := 1
	switch {
	case m[4] != "":
		position = 4
	case m[3] != "":
		position = 3
	case m[2] != "":
		position = 2
	}
	// 2.x-dev and 3.0.x-dev shift to the next number, which the groups above did not match.
	if m[8] != "" {
		position++
	}
	low, err := Normalize((constraint + devSuffix(m[5], m[7], m[8]))[1:])
	if err != nil {
		return nil, err
	}
	high := manipulateVersion(m, max(1, position-1), 1) + "-dev"
	return []Constraint{NewSingle(OpGE, low), NewSingle(OpLT, high)}, nil
}

func caret(constraint string, m []string) ([]Constraint, error) {
	position := 3
	if m[1] != "0" || m[2] == "" {
		position = 1
	} else if m[2] != "0" || m[3] == "" {
		position = 2
	}
	low, err := Normalize((constraint + devSuffix(m[5], m[7], m[8]))[1:])
	if err != nil {
		return nil, err
	}
	high := manipulateVersion(m, position, 1) + "-dev"
	return []Constraint{NewSingle(OpGE, low), NewSingle(OpLT, high)}, nil
}

func hyphen(m []string) ([]Constraint, error) {
	from, to := m[hyphenRange.re.SubexpIndex("from")], m[hyphenRange.re.SubexpIndex("to")]
	low, err := Normalize(from)
	if err != nil {
		return nil, err
	}
	lower := NewSingle(OpGE, low+devSuffix(m[6], m[8], m[9]))

	// PHP's empty() here counts "0" as present.
	if (m[12] != "" && m[13] != "") || m[15] != "" || m[17] != "" || m[18] != "" {
		high, err := Normalize(to)
		if err != nil {
			return nil, err
		}
		return []Constraint{lower, NewSingle(OpLE, high)}, nil
	}
	if _, err := Normalize(to); err != nil {
		return nil, err
	}
	position := 2
	if m[12] == "" {
		position = 1
	}
	high := manipulateVersion([]string{"", m[11], m[12], m[13], m[14]}, position, 1) + "-dev"
	return []Constraint{lower, NewSingle(OpLT, high)}, nil
}

// devSuffix is the "-dev" a range's lower bound gets when the version has no stability of its own.
func devSuffix(stability, dev, xDev string) string {
	if empty(stability) && empty(dev) && empty(xDev) {
		return "-dev"
	}
	return ""
}

// manipulateVersion keeps the version parts up to position, adds increment to that part, and sets the
// rest to 0. Parts add as PHP numbers do, so an overflowing part prints as a float.
func manipulateVersion(m []string, position, increment int) string {
	parts := [5]string{}
	copy(parts[:], m)
	for i := 4; i > 0; i-- {
		switch {
		case i > position:
			parts[i] = "0"
		case i == position && increment != 0:
			parts[i] = phpAdd(parts[i], int64(increment))
		}
	}
	return parts[1] + "." + parts[2] + "." + parts[3] + "." + parts[4]
}

func phpAdd(number string, increment int64) string {
	if n, err := strconv.ParseInt(number, 10, 64); err == nil && n <= 1<<63-1-increment {
		return strconv.FormatInt(n+increment, 10)
	}
	return phpjson.FormatFloatString(phpjson.ToFloat(number) + float64(increment))
}

func expandStability(stability string) string {
	switch stability = strings.ToLower(stability); stability {
	case "a":
		return "alpha"
	case "b":
		return "beta"
	case "p", "pl":
		return "patch"
	case "rc":
		return "RC"
	}
	return stability
}

func group(m []string, i int) string {
	if i < len(m) {
		return m[i]
	}
	return ""
}

func orDefault(s, fallback string) string {
	if empty(s) {
		return fallback
	}
	return s
}

// empty is PHP's empty() for a matched group: "" and "0" are empty.
func empty(s string) bool { return s == "" || s == "0" }

// phpTrim is PHP's trim(), which strips NUL and vertical tab but not form feed.
func phpTrim(s string) string { return strings.Trim(s, " \t\n\r\x00\v") }

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// isNumeric reports a version of only digits and dots, such as a normalized release. It is always
// stable, which the regular expressions would find much more slowly.
func isNumeric(version string) bool {
	if version == "" {
		return false
	}
	for i := 0; i < len(version); i++ {
		if c := version[i]; c != '.' && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}
