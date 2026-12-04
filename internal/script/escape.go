// Package script runs the root package's scripts as Composer's EventDispatcher does: shell commands,
// @php, @composer, @putenv and references to other scripts here, and PHP callbacks through the bridge.
package script

import "strings"

// Escape is ProcessExecutor::escape: an argument quoted for the shell that runs scripts.
func Escape(argument string) string {
	return "'" + strings.ReplaceAll(argument, "'", `'\''`) + "'"
}
