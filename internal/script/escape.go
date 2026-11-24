// Package script runs the root package's scripts as Composer's EventDispatcher does: shell commands,
// @php, @composer, @putenv and references to other scripts here, and PHP callbacks through the bridge.
package script

import (
	"regexp"
	"runtime"
	"strings"
)

// Escape is ProcessExecutor::escape: an argument quoted for the shell that runs scripts.
func Escape(argument string) string {
	return escapeFor(argument, runtime.GOOS == "windows")
}

var (
	cmdQuotes      = regexp.MustCompile(`(\\*)"`)
	cmdVariable    = regexp.MustCompile(`%[^%]+%|![^!]+!`)
	cmdTrailing    = regexp.MustCompile(`(\\*)$`)
	cmdMeta        = regexp.MustCompile(`(["^&|<>()%])`)
	cmdExclamation = regexp.MustCompile(`(!)`)
	// cmdLookalikes are the characters that Windows' "Best Fit" conversion turns into quotes, colons or slashes.
	cmdLookalikes = strings.NewReplacer("\n", " ",
		"＂", `"`, "ʺ", `"`, "〝", `"`, "〞", `"`, "̎", `"`,
		"：", ":", "։", ":", "∶", ":",
		"／", "/", "⁄", "/", "∕", "/", "´", "/")
)

func escapeFor(argument string, windows bool) string {
	if !windows {
		return "'" + strings.ReplaceAll(argument, "'", `'\''`) + "'"
	}
	if argument == "" {
		return `""`
	}
	argument = cmdLookalikes.Replace(argument)
	quote := strings.ContainsAny(argument, " \t,")
	dquotes := strings.Count(argument, `"`)
	argument = cmdQuotes.ReplaceAllString(argument, `$1$1\"`)
	meta := dquotes > 0 || cmdVariable.MatchString(argument)
	if !meta && !quote {
		quote = strings.ContainsAny(argument, "^&|<>()")
	}
	if quote {
		argument = `"` + cmdTrailing.ReplaceAllString(argument, "$1$1") + `"`
	}
	if meta {
		argument = cmdMeta.ReplaceAllString(argument, "^$1")
		argument = cmdExclamation.ReplaceAllString(argument, "^^$1")
	}
	return argument
}
