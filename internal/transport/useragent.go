package transport

import (
	"runtime"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/release"
)

// UserAgentInfo is what the User-Agent header reports besides Pico's version.
type UserAgentInfo struct {
	// PHPVersion is the PHP that Pico already probed, empty when it did not start PHP.
	PHPVersion string
	// PlatformPHP is config.platform.php, when set.
	PlatformPHP string
	CI          bool
	// Agent is the coding agent running Pico, from AIAgent, or empty.
	Agent string
	// Command is the running command, with an operation such as "update" appended when it differs.
	Command string
}

var commandChars = lazyregexp.New(`[^a-zA-Z0-9:_-]`)

// UserAgent is Pico's User-Agent, in the shape of Composer's (decision 0003):
// Pico/<version> (<os>; <release>; PHP <x>; Go <x>; Platform-PHP <x>; CI; agent:<x>; cmd:<x>).
func UserAgent(info UserAgentInfo) string {
	osName, osRelease := uname()
	fields := []string{osName, osRelease}
	if info.PHPVersion != "" {
		fields = append(fields, "PHP "+info.PHPVersion)
	}
	fields = append(fields, "Go "+strings.TrimPrefix(runtime.Version(), "go"))
	if info.PlatformPHP != "" {
		fields = append(fields, "Platform-PHP "+info.PlatformPHP)
	}
	if info.CI {
		fields = append(fields, "CI")
	}
	if info.Agent != "" {
		fields = append(fields, "agent:"+info.Agent)
	}
	if command := commandChars.ReplaceAllString(info.Command, ""); command != "" {
		fields = append(fields, "cmd:"+command)
	}
	return "Pico/" + strings.TrimPrefix(release.Version, "v") + " (" + strings.Join(fields, "; ") + ")"
}
