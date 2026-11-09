package cli

import (
	"reflect"
	"testing"
)

var testDefinition = Definition{
	Arguments: []Argument{
		{Name: "command", Required: true},
		{Name: "packages", Array: true, Default: []string{}},
	},
	Options: []Option{
		{Name: "verbose", Shortcut: "v|vv|vvv", Default: false},
		{Name: "quiet", Shortcut: "q", Default: false},
		{Name: "no-interaction", Shortcut: "n", Default: false},
		{Name: "working-dir", Shortcut: "d", AcceptValue: true, ValueRequired: true},
		{Name: "format", AcceptValue: true, ValueRequired: true, Default: "txt"},
		{Name: "optional", Shortcut: "o", AcceptValue: true},
		{Name: "repeat", AcceptValue: true, ValueRequired: true, Array: true, Default: []string{}},
		{Name: "ansi", Negatable: true},
	},
}

func TestParseInputFollowsSymfonyArgvInput(t *testing.T) {
	tests := []struct {
		name      string
		tokens    []string
		arguments map[string]any
		options   map[string]any
	}{
		{"options anywhere", []string{"-q", "install", "--format=json", "a/b"},
			map[string]any{"command": "install", "packages": []string{"a/b"}},
			map[string]any{"quiet": true, "format": "json"}},
		{"value in the next token", []string{"install", "--format", "xml", "-d", "/tmp"},
			map[string]any{"command": "install"},
			map[string]any{"format": "xml", "working-dir": "/tmp"}},
		{"attached short value", []string{"install", "-d/tmp"},
			map[string]any{"command": "install"},
			map[string]any{"working-dir": "/tmp"}},
		{"stacked short flags", []string{"-nq", "install"},
			map[string]any{"command": "install"},
			map[string]any{"no-interaction": true, "quiet": true}},
		{"stacked flags ending in a value option", []string{"-nd/tmp", "install"},
			map[string]any{"command": "install"},
			map[string]any{"no-interaction": true, "working-dir": "/tmp"}},
		{"double dash ends options", []string{"install", "--", "-q", "--format"},
			map[string]any{"command": "install", "packages": []string{"-q", "--format"}},
			map[string]any{}},
		{"optional value left empty", []string{"install", "-o"},
			map[string]any{"command": "install"},
			map[string]any{"optional": nil}},
		{"optional value does not take an option", []string{"install", "--optional", "-q"},
			map[string]any{"command": "install"},
			map[string]any{"optional": nil, "quiet": true}},
		{"repeated array option", []string{"install", "--repeat", "a", "--repeat=b"},
			map[string]any{"command": "install"},
			map[string]any{"repeat": []string{"a", "b"}}},
		{"negated option", []string{"--no-ansi", "install"},
			map[string]any{"command": "install"},
			map[string]any{"ansi": false}},
		{"empty value after equals", []string{"install", "--format="},
			map[string]any{"command": "install"},
			map[string]any{"format": ""}},
		{"lone dash is an argument", []string{"install", "-"},
			map[string]any{"command": "install", "packages": []string{"-"}},
			map[string]any{}},
		{"repeated -v", []string{"-vvv", "install"},
			map[string]any{"command": "install"},
			map[string]any{"verbose": true}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input, err := parseInput(test.tokens, testDefinition)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(input.arguments, test.arguments) {
				t.Errorf("arguments %#v, want %#v", input.arguments, test.arguments)
			}
			if !reflect.DeepEqual(input.options, test.options) {
				t.Errorf("options %#v, want %#v", input.options, test.options)
			}
		})
	}
}

func TestParseInputErrorsMatchSymfony(t *testing.T) {
	noArguments := Definition{Arguments: []Argument{{Name: "command", Required: true}}, Options: testDefinition.Options}
	tests := []struct {
		tokens     []string
		definition Definition
		message    string
	}{
		{[]string{"install", "--nope"}, testDefinition, `The "--nope" option does not exist.`},
		{[]string{"install", "-x"}, testDefinition, `The "-x" option does not exist.`},
		{[]string{"install", "-qx"}, testDefinition, `The "-x" option does not exist.`},
		{[]string{"install", "--format"}, testDefinition, `The "--format" option requires a value.`},
		{[]string{"install", "--format", "-q"}, testDefinition, `The "--format" option requires a value.`},
		{[]string{"install", "--quiet=1"}, testDefinition, `The "--quiet" option does not accept a value.`},
		{[]string{"install", "--no-ansi=1"}, testDefinition, `The "--no-ansi" option does not accept a value.`},
		{[]string{"about", "extra"}, noArguments, `No arguments expected for "about" command, got "extra".`},
		{[]string{"about", "one", "two"}, Definition{Arguments: []Argument{{Name: "command"}, {Name: "package"}}}, `Too many arguments to "about" command, expected arguments "package".`},
		{[]string{"one", "two"}, Definition{Arguments: []Argument{{Name: "package"}}}, `Too many arguments, expected arguments "package".`},
		{[]string{"one"}, Definition{}, `No arguments expected, got "one".`},
	}
	for _, test := range tests {
		_, err := parseInput(test.tokens, test.definition)
		if err == nil || err.Error() != test.message {
			t.Errorf("%v: error %v, want %q", test.tokens, err, test.message)
		}
	}
}

func TestValidateReportsMissingArguments(t *testing.T) {
	definition := Definition{Arguments: []Argument{{Name: "command", Required: true}, {Name: "packages", Required: true, Array: true}, {Name: "constraint", Required: true}}}
	input, err := parseInput([]string{"require"}, definition)
	if err != nil {
		t.Fatal(err)
	}
	if err := input.validate(); err == nil || err.Error() != `Not enough arguments (missing: "packages, constraint").` {
		t.Fatalf("validate: %v", err)
	}
}

func TestRawTokenQueriesMatchSymfony(t *testing.T) {
	input := &Input{tokens: []string{"-vv", "--working-dir=/a", "install", "--", "--profile", "-d", "/b"}}
	if !input.hasParameterOption([]string{"-v"}, true) {
		t.Error("-v should match the -vv token, as Symfony matches by prefix")
	}
	if input.hasParameterOption([]string{"--profile"}, true) {
		t.Error("--profile after -- must not count when only parameters are checked")
	}
	if !input.hasParameterOption([]string{"--profile"}, false) {
		t.Error("--profile after -- counts when every token is checked")
	}
	if got := input.parameterOption([]string{"--working-dir", "-d"}, nil, true); got != "/a" {
		t.Errorf("working dir %v, want /a", got)
	}
}

func TestFirstArgumentSkipsOptionValues(t *testing.T) {
	tests := []struct {
		tokens []string
		want   string
	}{
		{[]string{"-d", "/tmp", "install"}, "install"},
		{[]string{"--working-dir", "/tmp", "show", "pkg"}, "show"},
		{[]string{"-q", "install"}, "install"},
		{[]string{"--", "install"}, "install"},
		{[]string{"--profile"}, ""},
	}
	for _, test := range tests {
		input, _ := parseInput(test.tokens, composerGlobal)
		if got := input.firstArgument(); got != test.want {
			t.Errorf("%v: first argument %q, want %q", test.tokens, got, test.want)
		}
	}
}

func FuzzParseInput(f *testing.F) {
	for _, seed := range []string{"install --format=json a/b", "-vvv -d /tmp show", "-- -q", "-nd/x", "--no-ansi=1", "-"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, line string) {
		var tokens []string
		start := 0
		for i := 0; i <= len(line); i++ {
			if i == len(line) || line[i] == ' ' {
				tokens = append(tokens, line[start:i])
				start = i + 1
			}
		}
		input, _ := parseInput(tokens, testDefinition)
		_ = input.firstArgument()
	})
}
