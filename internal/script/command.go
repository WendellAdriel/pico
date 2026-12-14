package script

import (
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
)

// isPHPScript reports a Class::method callback.
func isPHPScript(callable string) bool {
	return !strings.Contains(callable, " ") && strings.Contains(callable, "::")
}

// runsInHost reports a listener the PHP host runs: a static method or a command class.
func runsInHost(callable string) bool {
	return isPHPScript(callable) || isCommandClass(callable)
}

// isCommandClass reports a Symfony command class run as a script.
func isCommandClass(callable string) bool {
	return strings.Contains(callable, `\`) && !strings.Contains(callable, " ") && strings.HasSuffix(callable, "Command")
}

// CommandClasses finds the Symfony command classes scripts name.
type CommandClasses interface {
	// CommandClass describes class as the script's command, or gives nil when it is not a command.
	// description is the script's own, which a class that sets none takes.
	CommandClass(d *Dispatcher, name, class, description string) (*PluginCommand, error)
}

var className = lazyregexp.New(`^\\?[A-Za-z_\x{80}-\x{10FFFF}][A-Za-z0-9_\x{80}-\x{10FFFF}]*(?:\\[A-Za-z_\x{80}-\x{10FFFF}][A-Za-z0-9_\x{80}-\x{10FFFF}]*)*$`)

// IsClassName reports a script that may name a command class: a PHP class name, with or without a namespace.
func IsClassName(value string) bool {
	return className.MatchString(value)
}

// CommandClass describes the script name's value, a class name, when it is a Symfony command, which
// Composer's Application runs as the script's command instead of dispatching it; nil otherwise.
// Under --no-scripts no project code may run, so it loads no class. A name without a namespace asks PHP
// only when the root package's autoload rules could load it.
func (d *Dispatcher) CommandClass(name, class, description string) (*PluginCommand, error) {
	finder, found := d.PHPCode.(CommandClasses)
	if !d.RunScripts || !found || !IsClassName(class) {
		return nil, nil
	}
	if bare := strings.TrimPrefix(class, `\`); !strings.Contains(bare, `\`) && !d.mayAutoload(bare) {
		return nil, nil
	}
	return finder.CommandClass(d, name, class, description)
}

// isScriptReference reports @name, a call of another script.
func isScriptReference(callable string) bool {
	return strings.HasPrefix(callable, "@") && !strings.HasPrefix(callable, "@php ") && !strings.HasPrefix(callable, "@putenv ")
}

// scriptArgs matches EventDispatcher::splitScriptArgs's tokens; PCRE's \s includes \v.
var scriptArgs = lazyregexp.New(`(?:[^\t\n\v\f\r "']+|"[^"]*"|'[^']*'|["'])+`)

// splitScriptArgs is EventDispatcher::splitScriptArgs: it splits on whitespace, keeping quoted parts
// together and unquoting them.
func splitScriptArgs(command string) []string {
	tokens := scriptArgs.FindAllString(command, -1)
	for i, token := range tokens {
		tokens[i] = unquote(token)
	}
	return tokens
}

// unquote replaces each "..." or '...' pair with its content, as preg_replace with {(["'])(.*?)\1}s does.
func unquote(token string) string {
	var b strings.Builder
	for i := 0; i < len(token); i++ {
		c := token[i]
		if c == '"' || c == '\'' {
			if end := strings.IndexByte(token[i+1:], c); end >= 0 {
				b.WriteString(token[i+1 : i+1+end])
				i += end + 1
				continue
			}
		}
		b.WriteByte(c)
	}
	return b.String()
}

// placeholder is Symfony Process's "${:NAME}" parameter.
var placeholder = lazyregexp.New(`"\$\{:([_a-zA-Z]+[_a-zA-Z0-9]*)\}"`)

// replacePlaceholders is Process::replacePlaceholders: each "${:NAME}" becomes the escaped value of the
// environment variable NAME.
func replacePlaceholders(commandline string, lookup func(string) (string, bool)) (string, error) {
	var missing string
	replaced := placeholder.ReplaceAllStringFunc(commandline, func(match string) string {
		name := placeholder.FindStringSubmatch(match)[1]
		value, ok := lookup(name)
		if !ok {
			if missing == "" {
				missing = name
			}
			return match
		}
		return symfonyEscape(value)
	})
	if missing != "" {
		return "", &processError{message: `Command line is missing a value for parameter "` + missing + `": ` + commandline}
	}
	return replaced, nil
}

type processError struct{ message string }

func (e *processError) Error() string { return e.message }

// symfonyEscape is Symfony Process's escapeArgument, which quotes placeholder values.
func symfonyEscape(argument string) string {
	if argument == "" {
		return `""`
	}
	return Escape(argument)
}
