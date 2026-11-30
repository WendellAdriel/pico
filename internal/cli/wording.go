package cli

import (
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
)

// Composer's own files, variables, package names, repository types, and links keep their names in Pico's text.
var (
	keptComposerWords = lazyregexp.New(`https?://\S+|\bcomposer\.(?:json|lock)\b|\bCOMPOSER_[A-Z_]+|\$COMPOSER_[A-Z_]+|` +
		`\bcomposer[-/][A-Za-z0-9]|[./]composer\b|Composer\\|\\Composer\b|\bComposer plugins?\b|\bsymfony composer\b|\b[a-z]+ composer https?:`)
	pharCall     = lazyregexp.New(`\bphp composer\.phar\b`)
	pharFile     = lazyregexp.New(`\bcomposer\.phar\b`)
	composerCall = lazyregexp.New(`\bcomposer ([a-z][a-z-]*)\b`)
	composerWord = lazyregexp.New(`(?i)\bcomposer\b`)
)

// commandWords holds every command name and alias, to tell "composer require" from "composer config settings".
var commandWords = func() map[string]bool {
	words := map[string]bool{}
	for _, command := range composerCommands {
		words[command.Name] = true
		for _, alias := range command.Aliases {
			words[alias] = true
		}
	}
	return words
}()

// PicoWording rewrites Composer's descriptions and help to name Pico, leaving file names, environment
// variables, package names, and links as Composer has them.
func PicoWording(text string) string {
	if !strings.Contains(strings.ToLower(text), "composer") {
		return text
	}
	var kept []string
	text = keptComposerWords.ReplaceAllStringFunc(text, func(match string) string {
		kept = append(kept, match)
		return "\x00" + strconv.Itoa(len(kept)) + "\x00"
	})
	// A command line names the pico executable. Everywhere else the product is Pico.
	text = strings.ReplaceAll(text, "this composer package", "this package")
	text = pharCall.ReplaceAllString(text, "pico")
	// A command line in backticks can abbreviate the command, as `composer suggest` does.
	text = strings.ReplaceAll(text, "`composer ", "`pico ")
	text = composerCall.ReplaceAllStringFunc(text, func(match string) string {
		if name := strings.TrimPrefix(match, "composer "); commandWords[name] {
			return "pico " + name
		}
		return match
	})
	text = pharFile.ReplaceAllString(text, "Pico")
	text = composerWord.ReplaceAllString(text, "Pico")
	text = strings.ReplaceAll(text, "edit pico config settings", "edit Pico config settings")
	text = strings.ReplaceAll(text, "Failed to initialize global Pico:", "Failed to load the global project:")
	for i, match := range kept {
		text = strings.Replace(text, "\x00"+strconv.Itoa(i+1)+"\x00", match, 1)
	}
	return text
}

// withPicoWording returns a copy of a Composer command whose texts name Pico.
func withPicoWording(command Command) Command {
	command.Description = PicoWording(command.Description)
	command.Help = PicoWording(command.Help)
	arguments := slices.Clone(command.Definition.Arguments)
	for i := range arguments {
		arguments[i].Description = PicoWording(arguments[i].Description)
	}
	options := slices.Clone(command.Definition.Options)
	for i := range options {
		options[i].Description = PicoWording(options[i].Description)
	}
	command.Definition = Definition{Arguments: arguments, Options: options}
	return command
}
