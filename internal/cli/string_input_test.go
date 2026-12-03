package cli

import (
	"slices"
	"testing"
)

// The cases follow Symfony's StringInputTest::getTokenizeData.
func TestTokenizeStringInputMatchesSymfony(t *testing.T) {
	cases := []struct {
		input string
		want  []string
	}{
		{"", nil},
		{"foo", []string{"foo"}},
		{"  foo  bar  ", []string{"foo", "bar"}},
		{`"quoted"`, []string{"quoted"}},
		{`'quoted'`, []string{"quoted"}},
		{`"quo\"ted"`, []string{`quo"ted`}},
		{`'quo\'ted'`, []string{`quo'ted`}},
		{`"quo\'ted"`, []string{`quo'ted`}},
		{`"quo\\ted"`, []string{`quo\ted`}},
		{`--long-option=foo`, []string{"--long-option=foo"}},
		{`--long-option="foo bar"`, []string{"--long-option=foo bar"}},
		{`--long-option="foo bar""another"`, []string{"--long-option=foo baranother"}},
		{`--long-option='foo bar'`, []string{"--long-option=foo bar"}},
		{`--long-option='foo bar''another'`, []string{"--long-option=foo baranother"}},
		{`--long-option='foo bar'"another"`, []string{"--long-option=foo baranother"}},
		{`foo -a -ffoo --long bar`, []string{"foo", "-a", "-ffoo", "--long", "bar"}},
		{`\"foo\"`, []string{`"foo"`}},
		{`--long-option=foo\ bar`, []string{"--long-option=foo bar"}},
	}
	for _, c := range cases {
		got, err := tokenizeStringInput(c.input)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("tokenize(%q) = %q, %v; want %q", c.input, got, err, c.want)
		}
	}
}
