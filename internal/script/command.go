package script

import (
	"regexp"
	"strings"
)

// isPHPScript reports a Class::method callback.
func isPHPScript(callable string) bool {
	return !strings.Contains(callable, " ") && strings.Contains(callable, "::")
}

// isCommandClass reports a Symfony command class run as a script.
func isCommandClass(callable string) bool {
	return strings.Contains(callable, `\`) && !strings.Contains(callable, " ") && strings.HasSuffix(callable, "Command")
}

// CommandClasses finds the Symfony command classes scripts name.
type CommandClasses interface {
	// CommandClass reports whether class is a command and gives the description it sets.
	CommandClass(d *Dispatcher, name, class string) (description string, ok bool, err error)
}

var className = regexp.MustCompile(`^\\?[A-Za-z_\x{80}-\x{10FFFF}][A-Za-z0-9_\x{80}-\x{10FFFF}]*(?:\\[A-Za-z_\x{80}-\x{10FFFF}][A-Za-z0-9_\x{80}-\x{10FFFF}]*)+$`)

// IsClassName reports a script that may name a command class: a namespaced PHP class name.
func IsClassName(value string) bool {
	return className.MatchString(value)
}

// CommandClass reports whether the script name's value, a class name, is a Symfony command, which
// Composer's Application runs as the script's command instead of dispatching it, and its description.
func (d *Dispatcher) CommandClass(name, class string) (description string, ok bool, err error) {
	finder, found := d.PHPCode.(CommandClasses)
	if !found || !IsClassName(class) {
		return "", false, nil
	}
	return finder.CommandClass(d, name, class)
}

// isScriptReference reports @name, a call of another script.
func isScriptReference(callable string) bool {
	return strings.HasPrefix(callable, "@") && !strings.HasPrefix(callable, "@php ") && !strings.HasPrefix(callable, "@putenv ")
}

// scriptArgs matches EventDispatcher::splitScriptArgs's tokens; PCRE's \s includes \v.
var scriptArgs = regexp.MustCompile(`(?:[^\t\n\v\f\r "']+|"[^"]*"|'[^']*'|["'])+`)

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
var placeholder = regexp.MustCompile(`"\$\{:([_a-zA-Z]+[_a-zA-Z0-9]*)\}"`)

// replacePlaceholders is Process::replacePlaceholders: each "${:NAME}" becomes the escaped value of the
// environment variable NAME.
func replacePlaceholders(commandline string, lookup func(string) (string, bool), windows bool) (string, error) {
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
		return symfonyEscape(value, windows)
	})
	if missing != "" {
		return "", &processError{message: `Command line is missing a value for parameter "` + missing + `": ` + commandline}
	}
	return replaced, nil
}

type processError struct{ message string }

func (e *processError) Error() string { return e.message }

var (
	symfonySpecial = regexp.MustCompile(`[()%!^"<>&|\t\n\v\f\r [\]=;*?'$]`)
	// PCRE's $ also matches before a final newline.
	symfonyTrailing = regexp.MustCompile(`(\\+)(\n?)$`)
	symfonyQuoted   = strings.NewReplacer(`"`, `""`, "^", `"^^"`, "%", `"^%"`, "!", `"^!"`, "\n", "!LF!")
)

// symfonyEscape is Symfony Process's escapeArgument, which quotes placeholder values.
func symfonyEscape(argument string, windows bool) string {
	if argument == "" {
		return `""`
	}
	if !windows {
		return "'" + strings.ReplaceAll(argument, "'", `'\''`) + "'"
	}
	argument = strings.ReplaceAll(argument, "\x00", "?")
	if !symfonySpecial.MatchString(argument) {
		return argument
	}
	argument = symfonyTrailing.ReplaceAllString(argument, "$1$1$2")
	return `"` + symfonyQuoted.Replace(argument) + `"`
}
