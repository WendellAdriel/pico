package cli

import (
	"errors"
	"slices"
	"testing"
)

func testRegistry() *registry {
	commands := make([]*Command, len(composerCommands))
	for i := range composerCommands {
		command := withPicoOptions(composerCommands[i])
		commands[i] = &command
	}
	return newRegistry(commands)
}

func TestFindResolvesNamesAliasesAndAbbreviations(t *testing.T) {
	r := testRegistry()
	for name, want := range map[string]string{
		"install": "install", "i": "install", "inst": "install", "INSTALL": "install",
		"why": "depends", "dump": "dump-autoload", "self": "self-update", "upgrade": "update", "u": "update",
		"rem": "remove", "ru": "run-script", "r": "require", "add": "require", "rm": "remove", "uninstall": "remove",
	} {
		command, err := r.find(name, 80)
		if err != nil {
			t.Errorf("find(%q): %v", name, err)
			continue
		}
		if command.Name != want {
			t.Errorf("find(%q) = %s, want %s", name, command.Name, want)
		}
	}
}

func TestFindReportsAmbiguityAndUnknownNamesLikeSymfony(t *testing.T) {
	r := testRegistry()
	_, err := r.find("re", 80)
	var notFound *CommandNotFoundError
	if !errors.As(err, &notFound) || len(notFound.Alternatives) < 2 {
		t.Fatalf("find(re): %v", err)
	}
	want := "Command \"re\" is ambiguous.\nDid you mean one of these?\n" +
		"    require    Adds required packages to your composer.json and install...\n" +
		"    remove     Removes a package from the require or require-dev\n" +
		"    reinstall  Uninstalls and reinstalls the given package names\n" +
		"    repository Manages repositories."
	if err.Error() != want {
		t.Errorf("message:\n%s\nwant:\n%s", err.Error(), want)
	}

	_, err = r.find("instll", 80)
	if err == nil || !errors.As(err, &notFound) {
		t.Fatalf("find(instll): %v", err)
	}
	if notFound.Message != "Command \"instll\" is not defined.\n\nDid you mean this?\n    install" {
		t.Errorf("message %q", notFound.Message)
	}

	_, err = r.find("_comp", 80)
	if err == nil || err.Error() != `The command "_comp" does not exist.` {
		t.Errorf("hidden command found by abbreviation: %v", err)
	}
}

func TestAlternativesSortAsPHPNaturalCaseKsort(t *testing.T) {
	// The order PHP's stable ksort with SORT_NATURAL | SORT_FLAG_CASE gives these names; "a 1" and "a1" tie.
	want := []string{"a01", "a 1", "a1", "a10", "ab", "a b", "a_b", "Ba2"}
	got := findAlternatives("a", []string{"a_b", "Ba2", "a10", "a 1", "ab", "a1", "a b", "a01"})
	if !slices.Equal(got, want) {
		t.Errorf("alternatives %q, want %q", got, want)
	}
}

func TestLevenshteinCountsEdits(t *testing.T) {
	for _, test := range []struct {
		a, b string
		want int
	}{{"", "abc", 3}, {"instal", "install", 1}, {"kitten", "sitting", 3}, {"same", "same", 0}} {
		if got := levenshtein(test.a, test.b); got != test.want {
			t.Errorf("levenshtein(%q, %q) = %d", test.a, test.b, got)
		}
	}
}
