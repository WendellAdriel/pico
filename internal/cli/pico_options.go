package cli

import "maps"

// picoOptions are the options Pico adds to Composer's commands. Machine formats list them too, after
// Composer's own.
var picoOptions = map[string][]Option{
	"config": {
		{Name: "convert", Description: "With --global, writes config.yaml from config.json and auth.yaml from auth.json. Pico then writes the JSON files from them.", Default: false},
	},
	"init": {
		{Name: "force", Description: "Converts composer.json into pico.yaml again, replacing pico.yaml.", Default: false},
	},
	"install": {
		{Name: "frozen", Description: "Fails with exit code 4 instead of importing or changing the lock files (for CI).", Default: false},
		{Name: "offline", Description: "Installs only from what this machine has, and fails before changing anything when a package is missing (for CI). PICO_OFFLINE=1 does the same.", Default: false},
	},
}

// picoAliases are the aliases Pico adds to Composer's commands, listed after Composer's own.
var picoAliases = map[string][]string{
	"require": {"add"},
}

// withPicoOptions returns a copy of a command with Pico's options and aliases added.
func withPicoOptions(command Command) Command {
	if aliases := picoAliases[command.Name]; len(aliases) > 0 {
		command.Aliases = append(append([]string(nil), command.Aliases...), aliases...)
	}
	extra := picoOptions[command.Name]
	if len(extra) == 0 {
		return command
	}
	options := append(append([]Option(nil), command.Definition.Options...), extra...)
	command.Definition = Definition{Arguments: command.Definition.Arguments, Options: options}
	return command
}

// PicoOptionNames lists the long names of the options Pico adds, for tests that compare with Composer.
func PicoOptionNames() []string {
	var names []string
	for _, options := range picoOptions {
		for _, option := range options {
			names = append(names, option.Name)
		}
	}
	return names
}

// PicoAliases maps each command to the aliases Pico adds, its own commands' aliases included, for tests
// that compare with Composer.
func PicoAliases() map[string][]string {
	aliases := maps.Clone(picoAliases)
	for _, command := range picoCommands {
		if len(command.Aliases) > 0 {
			aliases[command.Name] = command.Aliases
		}
	}
	return aliases
}
