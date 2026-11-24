package script

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	// windowsQuoted is prepareWindowsCommandLine's pattern for quoted parts; group 1 is set when the part
	// holds Symfony's escape sequences.
	windowsQuoted          = regexp.MustCompile(`"(?:([^"%!^]*(?:(?:!LF!|"(?:\^[%!^])?")[^"%!^]*)+)|[^"]*)"`)
	backslashesBeforeQuote = regexp.MustCompile(`(\\*)"`)
)

// windowsSequences are replaced one after the other, as str_replace with arrays does.
var windowsSequences = [][2]string{{"!LF!", "\n"}, {`"^!"`, "!"}, {`"^%"`, "%"}, {`"^^"`, "^"}, {`""`, `"`}}

// windowsVariablePrefix keeps the variables of one command line apart from the user's.
func windowsVariablePrefix() string {
	return "pico" + strconv.FormatInt(time.Now().UnixNano(), 36)
}

// prepareWindowsCommandLine is Process::prepareWindowsCommandLine without the cmd.exe wrapping: quoted
// parts with characters cmd.exe expands are moved into environment variables referenced as !name!.
func prepareWindowsCommandLine(commandline string, env *[]string) string {
	prefix := windowsVariablePrefix()
	count := 0
	cache := map[string]string{}
	return windowsQuoted.ReplaceAllStringFunc(commandline, func(match string) string {
		groups := windowsQuoted.FindStringSubmatchIndex(match)
		if groups[2] < 0 {
			return match
		}
		if cached, ok := cache[match]; ok {
			return cached
		}
		value := strings.ReplaceAll(match[groups[2]:groups[3]], "\x00", "?")
		if !strings.ContainsAny(value, "\"%!\n") {
			return `"` + value + `"`
		}
		for _, sequence := range windowsSequences {
			value = strings.ReplaceAll(value, sequence[0], sequence[1])
		}
		value = `"` + backslashesBeforeQuote.ReplaceAllString(value, `$1$1\"`) + `"`
		count++
		name := prefix + strconv.Itoa(count)
		*env = append(*env, name+"="+value)
		cache[match] = "!" + name + "!"
		return cache[match]
	})
}
