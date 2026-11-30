package cli

import (
	"slices"
	"strings"
	"testing"
)

func TestXMLFollowsLibxmlFormatting(t *testing.T) {
	root := element("a").attr("q", "x\"<&\n").add(
		element("empty"),
		textElement("text", "1 < 2 & 3 > 2\r"),
		element("nested", textElement("b", "")),
	)
	want := "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n" +
		"<a q=\"x&quot;&lt;&amp;&#10;\">\n" +
		"  <empty/>\n" +
		"  <text>1 &lt; 2 &amp; 3 &gt; 2&#13;</text>\n" +
		"  <nested>\n" +
		"    <b></b>\n" +
		"  </nested>\n" +
		"</a>\n"
	if got := xmlDocument(root); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestDefaultsAreWrittenAsPHPWritesThem(t *testing.T) {
	for _, test := range []struct {
		value     any
		export    string
		text      string
		xmlValues int
	}{
		{nil, "NULL", "", 0},
		{false, "false", "false", 1},
		{"0", "'0'", `"0"`, 0},
		{`it's \ here`, `'it\'s \\ here'`, `"it's \ here"`, 1},
		{[]string{}, "array ()", "[]", 0},
		{[]string{"a", "b"}, "array (  0 => 'a',  1 => 'b',)", `["a","b"]`, 2},
		{pluginDefault([]byte("60.0")), "60.0", "60", 1},
		{pluginDefault([]byte("1.5")), "1.5", "1.5", 1},
		{pluginDefault([]byte("0")), "0", "0", 0},
		// Expected values from PHP 8.5's var_export and json_encode.
		{
			pluginDefault([]byte(`["a",1,1.5,60.0,true,null,["x"],{"k":"v"}]`)),
			"array (  0 => 'a',  1 => 1,  2 => 1.5,  3 => 60.0,  4 => true,  5 => NULL,  6 =>   array (    0 => 'x',  ),  7 =>   array (    'k' => 'v',  ),)",
			`["a",1,1.5,60,true,null,["x"],{"k":"v"}]`, 6,
		},
		{
			pluginDefault([]byte(`{"k":{"n":[1,2]},"5":"x"}`)),
			"array (  'k' =>   array (    'n' =>     array (      0 => 1,      1 => 2,    ),  ),  5 => 'x',)",
			`{"k":{"n":[1,2]},"5":"x"}`, 1,
		},
	} {
		if got := varExport(test.value); got != test.export {
			t.Errorf("varExport(%#v) = %s, want %s", test.value, got, test.export)
		}
		if got := defaultValueText(test.value); got != test.text {
			t.Errorf("defaultValueText(%#v) = %s, want %s", test.value, got, test.text)
		}
		if got := len(xmlDefaults(test.value).children); got != test.xmlValues {
			t.Errorf("xmlDefaults(%#v) has %d values, want %d", test.value, got, test.xmlValues)
		}
	}
}

func TestMergedOptionsKeepTheirPlaceAndTakeApplicationDetails(t *testing.T) {
	command := Definition{Options: []Option{{Name: "verbose", Description: "command"}, {Name: "dry-run"}}}
	merged := command.withOptions([]Option{{Name: "help"}, {Name: "verbose", Description: "application"}})
	names := []string{}
	for _, o := range merged.Options {
		names = append(names, o.Name)
	}
	if len(names) != 3 || names[0] != "verbose" || names[2] != "help" || merged.Options[0].Description != "application" {
		t.Errorf("merged %v, first description %q", names, merged.Options[0].Description)
	}
}

func TestWrapKeepsOptionNamesWhole(t *testing.T) {
	got := wrap("Implicitly enables `--optimize-autoloader`.", 24)
	want := []string{"Implicitly enables", "`--optimize-autoloader`."}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestNarrowListPutsDescriptionsUnderNames(t *testing.T) {
	r := runApp(t, []string{"list"}, withEnv("COLUMNS", "50"))
	if !strings.Contains(r.stdout, "│ install, i ") || !strings.Contains(r.stdout, "│   Installs the project dependencies") {
		t.Errorf("narrow list:\n%s", r.stdout)
	}
}
