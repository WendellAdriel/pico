// Package gitutil runs git as Composer's Git utility does: with a cleaned environment and flags chosen
// for the installed git version.
package gitutil

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/version"
)

// Git runs git commands in a cleaned environment.
type Git struct {
	// Environ is the environment git runs in, after CleanEnv.
	Environ []string
	// Version is the installed git version, empty when git is missing or unreadable.
	Version string
}

var versionLine = lazyregexp.New(`(?m)^git version (\d+(?:\.\d+)+)`)

// New detects git's version and cleans environ as Git::cleanEnv does: no credential prompts, no
// variables from a running git hook, no repository fsmonitor, C messages and no DYLD_LIBRARY_PATH.
func New(ctx context.Context, environ []string) *Git {
	g := &Git{Environ: environ}
	if out, _, ok := g.Run(ctx, "", "git", "--version"); ok {
		if m := versionLine.FindStringSubmatch(out); m != nil {
			g.Version = m[1]
		}
	}
	if g.AtLeast("2.3.0") {
		g.Environ = SetEnv(g.Environ, "GIT_TERMINAL_PROMPT", "0")
	} else {
		g.Environ = SetEnv(g.Environ, "GIT_ASKPASS", "echo")
	}
	g.disableFsmonitor()
	for _, name := range []string{"GIT_DIR", "GIT_WORK_TREE"} {
		if value, ok := LookupEnv(g.Environ, name); ok && phpjson.Truthy(value) {
			g.Environ = UnsetEnv(g.Environ, name)
		}
	}
	g.Environ = SetEnv(g.Environ, "LANGUAGE", "C")
	g.Environ = UnsetEnv(g.Environ, "DYLD_LIBRARY_PATH")
	return g
}

// disableFsmonitor keeps git from running a fsmonitor command a repository configures, through the
// GIT_CONFIG_COUNT keys git 2.31 added, unless the environment already sets core.fsmonitor.
func (g *Git) disableFsmonitor() {
	if !g.AtLeast("2.31.0") {
		return
	}
	value, _ := LookupEnv(g.Environ, "GIT_CONFIG_COUNT")
	count := int(phpjson.ToInt(value))
	for i := range count {
		if key, _ := LookupEnv(g.Environ, "GIT_CONFIG_KEY_"+strconv.Itoa(i)); key == "core.fsmonitor" {
			return
		}
	}
	g.Environ = SetEnv(g.Environ, "GIT_CONFIG_KEY_"+strconv.Itoa(count), "core.fsmonitor")
	g.Environ = SetEnv(g.Environ, "GIT_CONFIG_VALUE_"+strconv.Itoa(count), "false")
	g.Environ = SetEnv(g.Environ, "GIT_CONFIG_COUNT", strconv.Itoa(count+1))
}

// AtLeast reports whether the installed git is at least the given version.
func (g *Git) AtLeast(min string) bool {
	return g.Version != "" && version.VersionCompare(g.Version, min, ">=")
}

// Run executes a program in dir (the current directory when empty) and returns its output and whether
// it exited with status 0.
func (g *Git) Run(ctx context.Context, dir string, args ...string) (stdout, stderr string, ok bool) {
	program, err := LookPath(args[0], g.Environ)
	if err != nil {
		return "", "", false
	}
	cmd := exec.CommandContext(ctx, program, args[1:]...) // #nosec G204 -- callers pass fixed VCS commands.
	cmd.Dir = dir
	cmd.Env = g.Environ
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	return out.String(), errOut.String(), err == nil
}

// NoShowSignatureFlags is getNoShowSignatureFlags: --no-show-signature from git 2.10 on.
func (g *Git) NoShowSignatureFlags() []string {
	if g.AtLeast("2.10.0-rc0") {
		return []string{"--no-show-signature"}
	}
	return nil
}

// RevListCommand is buildRevListCommand: git rev-list, with --no-commit-header from git 2.33 on.
func (g *Git) RevListCommand(args ...string) []string {
	command := []string{"git", "rev-list"}
	if g.AtLeast("2.33.0-rc0") {
		command = append(command, "--no-commit-header")
	}
	return append(command, args...)
}

var commitHeader = lazyregexp.New(`(?m)^commit [a-f0-9]{40}\n?`)

// ParseRevListOutput is parseRevListOutput: it drops the "commit <hash>" lines older git prints.
func (g *Git) ParseRevListOutput(output string) string {
	if g.AtLeast("2.33.0-rc0") {
		return output
	}
	return commitHeader.ReplaceAllString(output, "")
}

// LookPath finds a program on the PATH of environ, or of the process when environ has none.
func LookPath(name string, environ []string) (string, error) {
	path, ok := LookupEnv(environ, "PATH")
	if !ok {
		return exec.LookPath(name)
	}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			dir = "."
		}
		if program, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return program, nil
		}
	}
	return "", exec.ErrNotFound
}

// LookupEnv returns the last value of a variable in environ.
func LookupEnv(environ []string, name string) (string, bool) {
	for _, entry := range slices.Backward(environ) {
		if key, value, ok := strings.Cut(entry, "="); ok && key == name {
			return value, true
		}
	}
	return "", false
}

// SetEnv returns environ with the variable set to value.
func SetEnv(environ []string, name, value string) []string {
	return append(UnsetEnv(environ, name), name+"="+value)
}

// UnsetEnv returns environ without the variable.
func UnsetEnv(environ []string, name string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return key == name
	})
}

var lineBreak = lazyregexp.New(`\r?\n`)

// SplitLines is ProcessExecutor::splitLines: the trimmed output's lines.
func SplitLines(output string) []string {
	output = strings.Trim(output, phpjson.TrimSet)
	if output == "" {
		return nil
	}
	return lineBreak.Split(output, -1)
}
