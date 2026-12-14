package version

import (
	"errors"
	"regexp"
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	for _, c := range provider(t, "VersionParserTest::successfulNormalizedVersions") {
		got, err := Normalize(c.str(t, 0))
		if err != nil || got != c.str(t, 1) {
			t.Errorf("%s: Normalize(%q) = %q, %v; want %q", c.Name, c.str(t, 0), got, err, c.str(t, 1))
		}
	}
	for _, c := range provider(t, "VersionParserTest::failingNormalizedVersions") {
		if got, err := Normalize(c.str(t, 0)); !isParseError(err) {
			t.Errorf("%s: Normalize(%q) = %q, %v; want an error", c.Name, c.str(t, 0), got, err)
		}
	}
	for _, c := range provider(t, "VersionParserTest::isValidVersions") {
		if got := IsValid(c.str(t, 0)); got != c.boolean(t, 1) {
			t.Errorf("IsValid(%q) = %v", c.str(t, 0), got)
		}
	}
}

func TestNormalizeReportsAliasIssues(t *testing.T) {
	alias := regexp.MustCompile(`^([^,\s#]+)(?:#[^ ]+)? +as +([^,\s]+)$`)
	for _, c := range provider(t, "VersionParserTest::failingNormalizedVersionsWithBadAlias") {
		full := c.str(t, 0)
		m := alias.FindStringSubmatch(full)
		if _, err := NormalizeFull(m[1], full); err != nil {
			t.Errorf("%q: source: %v", full, err)
		}
		want := `Invalid version string "` + m[2] + `" in "` + full + `", the alias must be an exact version`
		if _, err := NormalizeFull(m[2], full); err == nil || err.Error() != want {
			t.Errorf("%q: got %v, want %s", full, err, want)
		}
	}
	for _, c := range provider(t, "VersionParserTest::failingNormalizedVersionsWithBadAliasee") {
		full := c.str(t, 0)
		m := alias.FindStringSubmatch(full)
		want := `Invalid version string "` + m[1] + `" in "` + full + `", the alias source must be an exact version, if it is a branch name you should prefix it with dev-`
		if _, err := NormalizeFull(m[1], full); err == nil || err.Error() != want {
			t.Errorf("%q: got %v, want %s", full, err, want)
		}
	}
}

func TestNormalizeBranchAndAliasPrefix(t *testing.T) {
	for _, c := range provider(t, "VersionParserTest::successfulNormalizedBranches") {
		if got := NormalizeBranch(c.str(t, 0)); got != c.str(t, 1) {
			t.Errorf("NormalizeBranch(%q) = %q, want %q", c.str(t, 0), got, c.str(t, 1))
		}
	}
	for _, c := range provider(t, "VersionParserTest::numericAliasVersions") {
		var want any
		c.arg(t, 1, &want)
		got, ok := ParseNumericAliasPrefix(c.str(t, 0))
		if (want == false && ok) || (want != false && (!ok || got != want)) {
			t.Errorf("ParseNumericAliasPrefix(%q) = %q, %v; want %v", c.str(t, 0), got, ok, want)
		}
	}
}

func TestParseStability(t *testing.T) {
	for _, c := range provider(t, "VersionParserTest::stabilityProvider") {
		if got := ParseStability(c.str(t, 1)); got != c.str(t, 0) {
			t.Errorf("ParseStability(%q) = %q, want %q", c.str(t, 1), got, c.str(t, 0))
		}
	}
	for input, want := range map[string]string{"rc": "RC", "BeTa": "beta"} {
		if got, err := NormalizeStability(input); err != nil || got != want {
			t.Errorf("NormalizeStability(%q) = %q, %v", input, got, err)
		}
	}
}

func TestParseConstraints(t *testing.T) {
	for _, c := range provider(t, "VersionParserTest::simpleConstraints") {
		assertParsesTo(t, c.str(t, 0), c.constraint(t, 1).String())
	}
	for _, name := range []string{"wildcardConstraints", "tildeConstraints", "caretConstraints", "hyphenConstraints"} {
		for _, c := range provider(t, "VersionParserTest::"+name) {
			want := c.constraint(t, 2)
			if string(c.Args[1]) != "null" {
				want = NewMulti([]Constraint{c.constraint(t, 1), want}, true)
			}
			assertParsesTo(t, c.str(t, 0), want.String())
		}
	}
	for _, c := range provider(t, "VersionParserTest::constraintProvider") {
		assertParsesTo(t, c.str(t, 0), c.str(t, 1))
	}
	for _, c := range provider(t, "VersionParserTest::multiConstraintProvider") {
		assertParsesTo(t, c.str(t, 0), "[> 2.0.0.0 <= 3.0.0.0]")
	}
	for _, c := range provider(t, "VersionParserTest::multiConstraintProvider2") {
		assertParsesTo(t, c.str(t, 0), "[[> 2.0.0.0 < 2.0.5.0-dev] || > 2.0.6.0]")
	}
	for _, c := range provider(t, "MultiConstraintTest::multiConstraintOptimizations") {
		assertParsesTo(t, c.str(t, 0), c.constraint(t, 1).String())
	}
	for input, want := range map[string]string{
		">=1.1.0-alpha4,<1.2.x-dev":                       "[>= 1.1.0.0-alpha4 < 1.2.9999999.9999999-dev]",
		">=1.1.0-alpha4,<1.2-beta2":                       "[>= 1.1.0.0-alpha4 < 1.2.0.0-beta2]",
		">2.0@stable,<=3.0@dev":                           "[> 2.0.0.0 <= 3.0.0.0-dev]",
		">2.0@stable,@dev":                                "[> 2.0.0.0 *]",
		">2.0@stable || 0@dev":                            "[> 2.0.0.0 || == 0.0.0.0]",
		"1.0@dev":                                         "== 1.0.0.0",
		">=1.0@beta":                                      ">= 1.0.0.0-beta",
		"dev-load-varnish-only-when-used as ^2.0@dev":     "== dev-load-varnish-only-when-used",
		"dev-load-varnish-only-when-used@dev as ^2.0@dev": "== dev-load-varnish-only-when-used",
		"1.0.x-dev#abcd123":                               "== 1.0.9999999.9999999-dev",
		"1.0.x-dev#trunk/@123":                            "== 1.0.9999999.9999999-dev",
	} {
		assertParsesTo(t, input, want)
	}
}

func TestParseConstraintsFails(t *testing.T) {
	inputs := []string{"1.0#abcd123", "1.0#trunk/@123"}
	for _, c := range provider(t, "VersionParserTest::failingConstraints") {
		inputs = append(inputs, c.str(t, 0))
	}
	for _, input := range inputs {
		if got, err := ParseConstraints(input); !isParseError(err) {
			t.Errorf("ParseConstraints(%q) = %v, %v; want an error", input, got, err)
		}
	}
	_, err := ParseConstraints("~>1.2")
	if err == nil || !strings.Contains(err.Error(), `Invalid operator "~>", you probably meant to use the "~" operator`) {
		t.Errorf("~>1.2: %v", err)
	}
}

func TestParseConstraintsKeepsPrettyString(t *testing.T) {
	parsed := mustParse(t, " ^1.0 || 2.0.* ")
	if parsed.PrettyString() != " ^1.0 || 2.0.* " {
		t.Errorf("pretty %q", parsed.PrettyString())
	}
	if mustParse(t, "~0.1 || ~1.0 !=1.0.1").Matches(NewSingle(OpEQ, "1.0.1.0")) {
		t.Error(`"~0.1 || ~1.0 !=1.0.1" allows 1.0.1.0`)
	}
}

func assertParsesTo(t *testing.T, input, want string) {
	t.Helper()
	parsed, err := ParseConstraints(input)
	if err != nil {
		t.Errorf("ParseConstraints(%q): %v", input, err)
		return
	}
	if parsed.String() != want {
		t.Errorf("ParseConstraints(%q) = %q, want %q", input, parsed.String(), want)
	}
}

func isParseError(err error) bool {
	var parseErr *Error
	return errors.As(err, &parseErr)
}

// Composer's VersionParserTest::provideIsUpgradeTests at 2.11.4: moving off a dev branch, the default
// branch included, is a downgrade (f1e5c2d69).
func TestIsUpgrade(t *testing.T) {
	tests := []struct {
		from, to string
		want     bool
	}{
		{"0.9.0.0", "1.0.0.0", true},
		{"1.0.0.0", "0.9.0.0", false},
		{"1.0.0.0", DefaultBranchAlias, true},
		{DefaultBranchAlias, DefaultBranchAlias, true},
		{DefaultBranchAlias, "1.0.0.0", false},
		{"1.0.0.0", "dev-foo", true},
		{"dev-foo", "dev-foo", true},
		{"dev-foo", "1.0.0.0", false},
		{"dev-foo", DefaultBranchAlias, false},
		{"dev-foo", "dev-bar", true},
		{"dev-master", "1.0.0.0", false},
		{"dev-main", "1.0.0.0", false},
		{"1.0.0.0", "dev-master", true},
		{"1.0.0.0", "dev-main", true},
		{"dev-main", "dev-master", true},
	}
	for _, test := range tests {
		if got, err := IsUpgrade(test.from, test.to); err != nil || got != test.want {
			t.Errorf("IsUpgrade(%q, %q) = %v, %v; want %v", test.from, test.to, got, err, test.want)
		}
	}
}
