package cli

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/ui"
)

// completionScript is Symfony's bash completion script, which calls _complete for each suggestion.
//
//go:embed completion.bash
var completionScript string

// The completion types CompletionInput tells apart.
const (
	completeArgumentValue = "argument_value"
	completeOptionValue   = "option_value"
	completeOptionName    = "option_name"
	completeNone          = "none"
)

// completionShells are the shells Symfony 5.4 has a completion script for.
var completionShells = []string{"bash"}

// runCompletion is DumpCompletionCommand::execute: the bash script named after the program, or with --debug,
// the completion log as it grows.
func runCompletion(c *Context) error {
	name := filepath.Base(c.App.self)
	if c.Input.OptionBool("debug") {
		return tailCompletionLog(c, name)
	}
	shell, _ := c.Input.Argument("shell").(string)
	if shell == "" {
		if value := envValue(c.Env, "SHELL"); value != "" {
			shell = filepath.Base(value)
		}
	}
	if !slices.Contains(completionShells, shell) {
		supported := strings.Join(completionShells, `", "`)
		if shell == "" {
			c.IO.Notify(ui.Normal, ui.Failure(fmt.Sprintf(`<error>Shell not detected, Symfony shell completion only supports "%s").</>`, supported),
				"Pico can't tell which shell you use", "Name it, as in <pico-name>pico completion bash</pico-name>."))
		} else {
			c.IO.Notify(ui.Normal, ui.Failure(
				fmt.Sprintf(`<error>Detected shell "%s", which is not supported by Symfony shell completion (supported shells: "%s").</>`, ui.Escape(shell), supported),
				"Pico can't complete "+ui.Escape(shell), "Completion works in bash only."))
		}
		return &ExitError{Code: 2}
	}
	if c.Env.StdoutTerminal && drawsReports(c.IO) {
		// A script printed on the terminal does nothing, so the terminal shows how to load it instead.
		view := startReport(c, "completion", shell)
		view.card(ui.Card{Tone: ui.ToneNote, Title: "Load completion in " + ui.Escape(shell),
			Body: []string{"Pico prints the script when its output goes to a file or eval, as in the commands below."},
			Try: []string{
				ui.Escape(`eval "$(` + name + ` completion ` + shell + `)"`),
				ui.Escape(name + " completion " + shell + " > ~/.local/share/bash-completion/completions/" + name),
			}})
		view.flush()
		return nil
	}
	script := strings.NewReplacer("{{ COMMAND_NAME }}", name, "{{ VERSION }}", c.App.version).Replace(completionScript)
	c.IO.WriteRaw(script)
	return nil
}

// tailCompletionLog prints the completion log and what is added to it until Pico is stopped.
func tailCompletionLog(c *Context, name string) error {
	path := completionLogPath(name)
	file, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0o644) // #nosec G302 G304 -- the log Symfony's completion writes.
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	buffer := make([]byte, 4096)
	for {
		n, err := file.Read(buffer)
		if n > 0 {
			c.IO.WriteRaw(string(buffer[:n]))
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if n > 0 {
			continue
		}
		select {
		case <-c.Ctx.Done():
			return nil
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func completionLogPath(name string) string {
	return filepath.Join(os.TempDir(), "sf_"+name+".log")
}

// composerLogError heads a failure in the completion debug log, as CompleteCommand logs it.
const composerLogError = "<error>Error!</error>"

// runComplete is CompleteCommand::execute: the values or options to suggest for the word under the cursor,
// one per line. A failure exits with 2 and prints nothing, unless -vvv asks for the error.
func runComplete(c *Context) error {
	s := &completer{c: c}
	err := s.run()
	var exit *ExitError
	if err == nil || errors.As(err, &exit) {
		return err
	}
	s.log(composerLogError, err.Error())
	if c.IO.Verbosity >= ui.Debug {
		return err
	}
	return &ExitError{Code: 2}
}

// completer answers one _complete call.
type completer struct {
	c *Context
	// p is the project suggestions read, and home is set while global completes in COMPOSER_HOME.
	p       *project.Project
	home    bool
	in      *completionInput
	command *Command
	debug   bool
	logName string
}

func (s *completer) run() error {
	in := s.c.Input
	s.debug = phpTruthy(envValue(s.c.Env, "SYMFONY_COMPLETION_DEBUG"))
	s.logName = filepath.Base(s.c.App.self)
	shell := in.OptionString("shell")
	if shell == "" {
		return errors.New(`The "--shell" option must be set.`)
	}
	if !slices.Contains(completionShells, shell) {
		return fmt.Errorf(`Shell completion is not supported for your shell: "%s" (supported: "%s").`, shell, strings.Join(completionShells, `", "`))
	}
	current := in.OptionString("current")
	if current == "" || current == "0" || !digitsOnly.MatchString(current) {
		return errors.New(`The "--current" option must be set and it must be an integer.`)
	}
	words, _ := in.Option("input").([]string)
	index, err := strconv.Atoi(current)
	if err != nil {
		return err
	}
	s.in = newCompletionInput(words, index)
	if err := s.in.bind(s.c.App.global); err != nil && !isConsoleError(err) {
		return err
	}
	s.log("", "<comment>"+time.Now().Format("2006-01-02 15:04:05")+"</>",
		`<info>Input:</> <comment>("|" indicates the cursor position)</>`, "  "+s.in.String(),
		"<info>Command:</>", "  "+strings.Join(s.c.Env.Args, " "), "<info>Messages:</>")

	var suggestions []string
	var options []Option
	s.command = s.findCommand()
	switch {
	case s.command == nil:
		s.log("  No command found, completing using the Application class.")
		suggestions, options = s.completeApplication()
	case s.in.mustSuggestArgument("command") && s.command.Name != s.in.value && !slices.Contains(s.command.Aliases, s.in.value):
		s.log("  No command found, completing using the Application class.")
		suggestions = nonEmpty(append([]string{s.command.Name}, s.command.Aliases...))
	default:
		if err := s.in.bind(s.c.App.mergedDefinition(s.command)); err != nil {
			return err
		}
		if s.in.kind == completeOptionName {
			s.log("  Completing option names for the <comment>" + s.command.Name + "</> command.")
			options = s.in.definition.Options
			break
		}
		s.log("  Completing using the <comment>"+s.command.Name+"</> class.",
			"  Completing <comment>"+s.in.kind+"</> for <comment>"+s.in.name+"</>")
		values, err := s.completeCommand(s.command, s.in)
		if err != nil {
			return err
		}
		suggestions = values
	}

	s.log("<info>Suggestions:</>")
	for _, option := range options {
		suggestions = append(suggestions, "--"+option.Name)
		if option.Negatable {
			suggestions = append(suggestions, "--no-"+option.Name)
		}
	}
	s.log("  " + strings.Join(suggestions, " "))
	s.c.IO.Write(strings.Join(suggestions, "\n"))
	return nil
}

// isConsoleError is Symfony's ExceptionInterface, which createCompletionInput ignores.
func isConsoleError(err error) bool {
	return errors.As(err, new(*consoleError))
}

// findCommand is the command the first argument names, or nil when it names none or several.
func (s *completer) findCommand() *Command {
	name := s.in.firstArgument()
	if name == "" {
		return nil
	}
	command, err := s.c.App.registry.find(name, s.c.App.width)
	if err != nil {
		return nil
	}
	return command
}

// completeApplication is Application::complete: command names and their aliases, or the global options.
func (s *completer) completeApplication() ([]string, []Option) {
	switch {
	case s.in.mustSuggestArgument("command"):
		var names []string
		for _, command := range s.c.App.registry.commands {
			if !command.Hidden {
				names = append(names, command.Name)
				names = append(names, command.Aliases...)
			}
		}
		return nonEmpty(names), nil
	case s.in.kind == completeOptionName:
		return nil, s.c.App.global.Options
	}
	return nil, nil
}

// mergedDefinition is the command's definition after mergeApplicationDefinition.
func (a *App) mergedDefinition(command *Command) Definition {
	return Definition{
		Arguments: append(slices.Clone(a.global.Arguments), command.Definition.Arguments...),
		Options:   command.Definition.withOptions(a.global.Options).Options,
	}
}

// log appends lines to the completion log when SYMFONY_COMPLETION_DEBUG is set.
func (s *completer) log(lines ...string) {
	if !s.debug {
		return
	}
	file, err := os.OpenFile(completionLogPath(s.logName), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644) // #nosec G302 G304 -- Symfony's completion log.
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }()
	_, _ = file.WriteString(strings.Join(lines, "\n") + "\n")
}

// nonEmpty is array_filter: the values that are not "" or "0".
func nonEmpty(values []string) []string {
	return slices.DeleteFunc(values, func(value string) bool { return value == "" || value == "0" })
}

// completionInput is Symfony's CompletionInput: the shell's words, the cursor's index among them, and
// what the word under the cursor completes once bound to a definition.
type completionInput struct {
	*Input
	words   []string
	current int
	kind    string
	name    string
	value   string
}

func newCompletionInput(words []string, current int) *completionInput {
	tokens := []string{}
	if len(words) > 0 {
		tokens = slices.Clone(words[1:])
	}
	return &completionInput{Input: &Input{tokens: tokens, lenient: true}, words: words, current: current}
}

// errCursor is the LogicException CompletionInput throws for a cursor past the words.
var errCursor = errors.New("Current index is invalid, it must be the number of input tokens or one more.")

// bind parses the words against definition, then works out what the cursor completes: an option name,
// an option's value, or an argument's value.
func (in *completionInput) bind(definition Definition) error {
	_ = in.Input.bind(definition)
	in.kind, in.name, in.value = "", "", ""
	if in.current > len(in.words) {
		return errCursor
	}
	free := in.current >= len(in.words)
	relevant := in.words[in.current-boolInt(free)]
	if relevant == "" {
		return errors.New("Uninitialized string offset 0")
	}
	if relevant[0] == '-' {
		optionToken, optionValue, _ := strings.Cut(relevant, "=")
		option, ok := in.optionFromToken(optionToken)
		if !ok && !free {
			in.kind, in.value = completeOptionName, relevant
			return nil
		}
		if ok && option.AcceptValue {
			in.kind, in.name, in.value = completeOptionValue, option.Name, optionValue
			if optionValue == "" || optionValue == "0" {
				in.value = ""
				if !strings.HasPrefix(optionToken, "--") && len(optionToken) > 2 {
					in.value = optionToken[2:]
				}
			}
			return nil
		}
	}
	previous := in.words[in.current-1]
	if previous != "" && previous[0] == '-' && strings.Trim(previous, "-") != "" {
		if option, ok := in.optionFromToken(previous); ok && option.AcceptValue {
			in.kind, in.name, in.value = completeOptionValue, option.Name, relevant
			return nil
		}
	}

	in.kind = completeArgumentValue
	if len(definition.Arguments) == 0 {
		return errors.New("Undefined variable $argumentName")
	}
	var last Argument
	for _, argument := range definition.Arguments {
		last = argument
		value, set := in.arguments[argument.Name]
		if !set {
			break
		}
		in.name = argument.Name
		switch value := value.(type) {
		case []string:
			in.value = value[len(value)-1]
		case string:
			in.value = value
		}
	}
	if free {
		if _, set := in.arguments[last.Name]; !set || last.Array {
			in.name, in.value = last.Name, ""
		} else {
			in.kind, in.name, in.value = completeNone, "", ""
		}
	}
	return nil
}

// optionFromToken is the option a word such as "--format" or "-f" names.
func (in *completionInput) optionFromToken(token string) (Option, bool) {
	name := strings.TrimLeft(token, "-")
	if name == "" || name == "0" {
		return Option{}, false
	}
	if len(token) > 1 && token[1] == '-' {
		return in.definition.option(name)
	}
	return in.definition.optionForShortcut(name[:1])
}

func (in *completionInput) mustSuggestArgument(name string) bool {
	return in.kind == completeArgumentValue && in.name == name
}

func (in *completionInput) mustSuggestOption(name string) bool {
	return in.kind == completeOptionValue && in.name == name
}

// String is CompletionInput::__toString: the words with "|" at the cursor.
func (in *completionInput) String() string {
	var b strings.Builder
	for i, word := range in.words {
		b.WriteString(word)
		if i == in.current {
			b.WriteString("|")
		}
		b.WriteString(" ")
	}
	if in.current >= len(in.words) {
		b.WriteString("|")
	}
	return strings.TrimRight(b.String(), " ")
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// inHome runs f with COMPOSER_HOME as the working directory, as GlobalCommand does.
func (s *completer) inHome(f func() error) error {
	config, err := s.c.createConfig(getwd(s.c.Env))
	if err != nil {
		return err
	}
	home, err := config.Get("home", 0)
	if err != nil {
		return err
	}
	dir, _ := home.(string)
	if err := os.MkdirAll(dir, 0o777); err != nil || !fsutil.IsDir(dir) {
		return errors.New("Could not create home directory")
	}
	previous := getwd(s.c.Env)
	if err := s.c.Env.Chdir(dir); err != nil {
		return fmt.Errorf(`Could not switch to home directory "%s"`, dir)
	}
	defer func() { _ = s.c.Env.Chdir(previous) }()
	return f()
}
