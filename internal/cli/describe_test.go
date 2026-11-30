package cli

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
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

// In a pico.yaml project, help on a terminal names pico.yaml where Composer means the project's own file,
// keeps composer.json where it means another file, and piped help keeps Composer's text.
func TestHelpNamesTheProjectsOwnFiles(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("pico.yaml", []byte("name: acme/app\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	terminal := func(command string) string {
		t.Helper()
		return ansi.Strip(runApp(t, []string{"help", command}, withTerminals(), withEnv("TERM", "xterm-256color")).stdout)
	}
	for command, want := range map[string]string{
		"update":         "according to pico.yaml",
		"init":           "Converts composer.json into pico.yaml again",
		"config":         "a different composer.json or config.json",
		"validate":       "path to composer.json file",
		"create-project": "with a composer.json file it installs",
	} {
		if got := strings.Join(strings.Fields(strings.ReplaceAll(terminal(command), "│", " ")), " "); !strings.Contains(got, want) {
			t.Errorf("help %s on a terminal lacks %q:\n%s", command, want, got)
		}
	}
	if piped := runApp(t, []string{"help", "update"}).stdout; !strings.Contains(piped, "according to composer.json") {
		t.Errorf("piped help changed Composer's text:\n%s", piped)
	}
}
