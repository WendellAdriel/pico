package cli

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/script"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Input is parsed command line input, following Symfony Console 5.4's ArgvInput.
// Argument values are a string or []string. Option values are true, false, nil, a string, or []string.
type Input struct {
	tokens     []string
	definition Definition
	arguments  map[string]any
	options    map[string]any
	parsed     []string
	// lenient skips tokens that fail to parse, as CompletionInput::parseToken does.
	lenient bool
}

// parseInput binds tokens to a definition. On an error, the values parsed before it stay set, as in Symfony.
func parseInput(tokens []string, definition Definition) (*Input, error) {
	input := &Input{tokens: tokens}
	return input, input.bind(definition)
}

func (in *Input) bind(definition Definition) error {
	in.definition = definition
	in.arguments, in.options = map[string]any{}, map[string]any{}
	in.parsed = slices.Clone(in.tokens)
	parseOptions := true
	for len(in.parsed) > 0 {
		token := in.parsed[0]
		in.parsed = in.parsed[1:]
		var err error
		switch {
		case parseOptions && token == "":
			err = in.parseArgument(token)
		case parseOptions && token == "--":
			parseOptions = false
		case parseOptions && strings.HasPrefix(token, "--"):
			err = in.parseLongOption(token)
		case parseOptions && token[0] == '-' && token != "-":
			err = in.parseShortOption(token)
		default:
			err = in.parseArgument(token)
		}
		if err != nil && !in.lenient {
			return err
		}
	}
	return nil
}

func (in *Input) parseShortOption(token string) error {
	name := token[1:]
	if len(name) > 1 {
		if option, ok := in.definition.optionForShortcut(name[:1]); ok && option.AcceptValue {
			return in.addShortOption(name[:1], name[1:], true)
		}
		return in.parseShortOptionSet(name)
	}
	return in.addShortOption(name, "", false)
}

func (in *Input) parseShortOptionSet(name string) error {
	for i := 0; i < len(name); i++ {
		option, ok := in.definition.optionForShortcut(name[i : i+1])
		if !ok {
			return consoleErrorf(`The "-%s" option does not exist.`, characterAt(name, i)).titled(ui.Escape("There's no -" + characterAt(name, i) + " option"))
		}
		if option.AcceptValue {
			if i == len(name)-1 {
				return in.addLongOption(option.Name, "", false)
			}
			return in.addLongOption(option.Name, name[i+1:], true)
		}
		if err := in.addLongOption(option.Name, "", false); err != nil {
			return err
		}
	}
	return nil
}

// characterAt returns the i-th character as PHP's mb_substr does for valid UTF-8, or the i-th byte otherwise.
func characterAt(name string, i int) string {
	if !utf8.ValidString(name) {
		return name[i : i+1]
	}
	runes := []rune(name)
	if i < len(runes) {
		return string(runes[i])
	}
	return ""
}

func (in *Input) parseLongOption(token string) error {
	name := token[2:]
	if before, value, found := strings.Cut(name, "="); found {
		if value == "" {
			in.parsed = append([]string{value}, in.parsed...)
		}
		return in.addLongOption(before, value, true)
	}
	return in.addLongOption(name, "", false)
}

func (in *Input) parseArgument(token string) error {
	count := len(in.arguments)
	arguments := in.definition.Arguments
	if count < len(arguments) {
		argument := arguments[count]
		if argument.Array {
			in.arguments[argument.Name] = []string{token}
		} else {
			in.arguments[argument.Name] = token
		}
		return nil
	}
	if count > 0 && count-1 < len(arguments) && arguments[count-1].Array {
		name := arguments[count-1].Name
		in.arguments[name] = append(in.arguments[name].([]string), token)
		return nil
	}

	expected := arguments
	commandName := ""
	if len(expected) > 0 && expected[0].Name == "command" {
		commandName, _ = in.arguments["command"].(string)
		expected = expected[1:]
	}
	names := make([]string, len(expected))
	for i, a := range expected {
		names[i] = a.Name
	}
	switch {
	case len(expected) > 0 && commandName != "":
		return consoleErrorf(`Too many arguments to "%s" command, expected arguments "%s".`, commandName, strings.Join(names, `" "`)).
			titled("Too many arguments", ui.Escape(commandName+" takes "+strings.Join(names, ", ")+"."))
	case len(expected) > 0:
		return consoleErrorf(`Too many arguments, expected arguments "%s".`, strings.Join(names, `" "`)).
			titled("Too many arguments", ui.Escape("Expected "+strings.Join(names, ", ")+"."))
	case commandName != "":
		return consoleErrorf(`No arguments expected for "%s" command, got "%s".`, commandName, token).
			titled(ui.Escape(commandName+" takes no arguments"), ui.Escape(`Pico got "`+token+`".`))
	default:
		return consoleErrorf(`No arguments expected, got "%s".`, token).titled("No arguments expected", ui.Escape(`Pico got "`+token+`".`))
	}
}

func (in *Input) addShortOption(shortcut, value string, hasValue bool) error {
	option, ok := in.definition.optionForShortcut(shortcut)
	if !ok {
		return consoleErrorf(`The "-%s" option does not exist.`, shortcut).titled(ui.Escape("There's no -" + shortcut + " option"))
	}
	return in.addLongOption(option.Name, value, hasValue)
}

// addLongOption sets an option. hasValue separates "--opt=" (an empty value) from "--opt" (no value).
func (in *Input) addLongOption(name, value string, hasValue bool) error {
	option, ok := in.definition.option(name)
	if !ok {
		negated, ok := in.definition.negated(name)
		if !ok {
			return consoleErrorf(`The "--%s" option does not exist.`, name).titled(ui.Escape("There's no --" + name + " option"))
		}
		if hasValue {
			return consoleErrorf(`The "--%s" option does not accept a value.`, name).titled(ui.Escape("--" + name + " takes no value"))
		}
		in.options[negated.Name] = false
		return nil
	}
	if hasValue && !option.AcceptValue {
		return consoleErrorf(`The "--%s" option does not accept a value.`, name).titled(ui.Escape("--" + name + " takes no value"))
	}
	if value == "" && option.AcceptValue && len(in.parsed) > 0 {
		next := in.parsed[0]
		in.parsed = in.parsed[1:]
		if next == "" || next[0] != '-' {
			value, hasValue = next, true
		} else {
			in.parsed = append([]string{next}, in.parsed...)
		}
	}

	var stored any = value
	if !hasValue {
		if option.ValueRequired {
			return consoleErrorf(`The "--%s" option requires a value.`, name).titled(ui.Escape("--" + name + " needs a value"))
		}
		stored = nil
		if !option.Array && !option.valueOptional() {
			stored = true
		}
	}
	if option.Array {
		values, _ := in.options[name].([]string)
		text, _ := stored.(string)
		in.options[name] = append(values, text)
		return nil
	}
	in.options[name] = stored
	return nil
}

func (in *Input) validate() error {
	var missing []string
	for _, a := range in.definition.Arguments {
		if _, given := in.arguments[a.Name]; !given && a.Required {
			missing = append(missing, a.Name)
		}
	}
	if len(missing) > 0 {
		return consoleErrorf(`Not enough arguments (missing: "%s").`, strings.Join(missing, ", ")).titled(ui.Escape("Missing " + strings.Join(missing, ", ")))
	}
	return nil
}

// Option returns an option's value, or its default when the command line did not set it.
func (in *Input) Option(name string) any {
	if value, ok := in.options[name]; ok {
		return value
	}
	option, _ := in.definition.option(name)
	return option.Default
}

func (in *Input) OptionString(name string) string {
	value, _ := in.Option(name).(string)
	return value
}

func (in *Input) OptionBool(name string) bool {
	value, _ := in.Option(name).(bool)
	return value
}

// Argument returns an argument's value, or its default when the command line did not set it.
func (in *Input) Argument(name string) any {
	if value, ok := in.arguments[name]; ok {
		return value
	}
	for _, a := range in.definition.Arguments {
		if a.Name == name {
			return a.Default
		}
	}
	return nil
}

func (in *Input) ArgumentString(name string) string {
	value, _ := in.Argument(name).(string)
	return value
}

// firstArgument follows ArgvInput::getFirstArgument: the first token that is neither an option nor an option's value.
func (in *Input) firstArgument() string {
	isOption := false
	for i, token := range in.tokens {
		if token != "" && token[0] == '-' {
			if strings.Contains(token, "=") || i+1 == len(in.tokens) {
				continue
			}
			name := token[len(token)-1:]
			if len(token) > 1 && token[1] == '-' {
				name = token[2:]
			}
			_, set := in.options[name]
			if !set {
				if option, ok := in.definition.optionForShortcut(name); ok {
					name = option.Name
					_, set = in.options[name]
				}
			}
			if set {
				if value, ok := in.options[name].(string); ok && in.tokens[i+1] == value {
					isOption = true
				}
			}
			continue
		}
		if isOption {
			isOption = false
			continue
		}
		return token
	}
	return ""
}

// String is ArgvInput::__toString: the tokens with values that are not plain words shell-escaped.
func (in *Input) String() string {
	tokens := make([]string, len(in.tokens))
	for i, token := range in.tokens {
		switch match := optionValue.FindStringSubmatch(token); {
		case match != nil:
			tokens[i] = match[1] + escapeToken(match[2])
		case token != "" && token != "0" && token[0] != '-':
			tokens[i] = escapeToken(token)
		default:
			tokens[i] = token
		}
	}
	return strings.Join(tokens, " ")
}

var (
	optionValue = lazyregexp.New(`^(-[^=]+=)((?s).+)`)
	plainToken  = lazyregexp.New(`^[A-Za-z0-9_-]+$`)
)

func escapeToken(token string) string {
	if plainToken.MatchString(token) {
		return token
	}
	return script.Escape(token)
}

// hasParameterOption follows ArgvInput::hasParameterOption, which matches raw tokens by prefix.
func (in *Input) hasParameterOption(values []string, onlyParams bool) bool {
	for _, token := range in.tokens {
		if onlyParams && token == "--" {
			return false
		}
		for _, value := range values {
			if token == value || strings.HasPrefix(token, leadingForm(value)) {
				return true
			}
		}
	}
	return false
}

// parameterOption follows ArgvInput::getParameterOption.
func (in *Input) parameterOption(values []string, fallback any, onlyParams bool) any {
	for i := 0; i < len(in.tokens); i++ {
		token := in.tokens[i]
		if onlyParams && token == "--" {
			return fallback
		}
		for _, value := range values {
			if token == value {
				if i+1 < len(in.tokens) {
					return in.tokens[i+1]
				}
				return nil
			}
			if leading := leadingForm(value); strings.HasPrefix(token, leading) {
				return token[len(leading):]
			}
		}
	}
	return fallback
}

func leadingForm(value string) string {
	if strings.HasPrefix(value, "--") {
		return value + "="
	}
	return value
}
