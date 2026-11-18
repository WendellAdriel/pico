package cli

import "strings"

// envOptions are the environment variables BaseCommand::initialize turns into options a command has.
var envOptions = []struct {
	name    string
	options []string
}{
	{"COMPOSER_NO_AUDIT", []string{"no-audit"}},
	{"COMPOSER_NO_DEV", []string{"no-dev", "update-no-dev"}},
	{"COMPOSER_PREFER_STABLE", []string{"prefer-stable"}},
	{"COMPOSER_PREFER_LOWEST", []string{"prefer-lowest"}},
	{"COMPOSER_MINIMAL_CHANGES", []string{"minimal-changes"}},
	{"COMPOSER_WITH_DEPENDENCIES", []string{"with-dependencies"}},
	{"COMPOSER_WITH_ALL_DEPENDENCIES", []string{"with-all-dependencies"}},
	{"COMPOSER_NO_SECURITY_BLOCKING", []string{"no-security-blocking"}},
	{"COMPOSER_NO_BLOCKING", []string{"no-blocking"}},
}

// applyEnvOptions is the option part of BaseCommand::initialize: --no-ansi implies --no-progress, and the
// environment switches on options the command line left off.
func applyEnvOptions(c *Context) {
	in, getenv := c.Input, c.Env.Getenv
	if in.hasParameterOption([]string{"--no-ansi"}, false) && in.hasOption("no-progress") {
		in.setOption("no-progress", true)
	}
	for _, env := range envOptions {
		value, _ := getenv(env.name)
		for _, option := range env.options {
			if in.hasOption(option) && !in.OptionBool(option) && phpTruthy(value) {
				in.setOption(option, true)
			}
		}
	}
	if in.hasOption("ignore-platform-reqs") && !in.OptionBool("ignore-platform-reqs") {
		if value, _ := getenv("COMPOSER_IGNORE_PLATFORM_REQS"); phpTruthy(value) {
			in.setOption("ignore-platform-reqs", true)
			c.IO.WriteError("<warning>COMPOSER_IGNORE_PLATFORM_REQS is set. You may experience unexpected errors.</warning>")
		}
	}
	if in.hasOption("ignore-platform-req") && (!in.hasOption("ignore-platform-reqs") || !in.OptionBool("ignore-platform-reqs")) {
		if value, ok := getenv("COMPOSER_IGNORE_PLATFORM_REQ"); ok && value != "" && len(inputList(in.Option("ignore-platform-req"))) == 0 {
			in.setOption("ignore-platform-req", strings.Split(value, ","))
			c.IO.WriteError("<warning>COMPOSER_IGNORE_PLATFORM_REQ is set to ignore " + value + ". You may experience unexpected errors.</warning>")
		}
	}
}

func (in *Input) hasOption(name string) bool {
	_, ok := in.definition.option(name)
	return ok
}

func (in *Input) setOption(name string, value any) {
	if in.options == nil {
		in.options = map[string]any{}
	}
	in.options[name] = value
}
