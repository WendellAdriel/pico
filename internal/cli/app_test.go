package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/banner"
	"github.com/WendellAdriel/pico/internal/release"
	"github.com/WendellAdriel/pico/internal/ui"
)

type result struct {
	stdout, stderr string
	code           int
	env            map[string]string
	chdir          string
}

type runOption func(*Env, map[string]string)

func withEnv(key, value string) runOption {
	return func(_ *Env, vars map[string]string) { vars[key] = value }
}

func withTerminals() runOption {
	return func(e *Env, _ map[string]string) {
		e.StdinTerminal, e.StdoutTerminal, e.StderrTerminal = true, true, true
	}
}

// withOneStream writes stderr into the stdout buffer, so a test sees both streams in the order a terminal shows them.
func withOneStream() runOption {
	return func(e *Env, _ map[string]string) { e.Stderr = e.Stdout }
}

func runApp(t *testing.T, args []string, options ...runOption) result {
	t.Helper()
	return runAppContext(t, context.Background(), args, options...)
}

// runAppContext runs Pico under ctx, which a test cancels as a signal does.
func runAppContext(t *testing.T, ctx context.Context, args []string, options ...runOption) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	vars := map[string]string{"COLUMNS": "80", "HOME": t.TempDir(), "COMPOSER_HOME": t.TempDir()}
	r := result{env: vars}
	// A platform probe may still read the environment after a failed install returns.
	var mu sync.Mutex
	env := &Env{
		Args:       append([]string{"pico"}, args...),
		Executable: "/usr/local/bin/pico",
		Stdin:      strings.NewReader(""),
		Stdout:     &stdout,
		Stderr:     &stderr,
		Getenv: func(key string) (string, bool) {
			mu.Lock()
			defer mu.Unlock()
			v, ok := vars[key]
			return v, ok
		},
		Environ: func() []string {
			mu.Lock()
			defer mu.Unlock()
			var list []string
			for k, v := range vars {
				list = append(list, k+"="+v)
			}
			return list
		},
		Setenv: func(key, value string) error {
			mu.Lock()
			defer mu.Unlock()
			vars[key] = value
			return nil
		},
		Chdir: func(dir string) error {
			r.chdir = dir
			return nil
		},
		Getwd: func() (string, error) { return r.chdir, nil },
		Stat:  os.Stat,
	}
	for _, option := range options {
		option(env, vars)
	}
	r.code = New("1.2.3", "2026-11-09 12:00:00").Run(ctx, env)
	r.stdout, r.stderr = stdout.String(), stderr.String()
	return r
}

func TestVersionPrintsOneLineOnStdout(t *testing.T) {
	r := runApp(t, []string{"--version"})
	if r.code != 0 || r.stdout != "Pico version 1.2.3 2026-11-09 12:00:00\n" || r.stderr != "" {
		t.Fatalf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	if r := runApp(t, []string{"-q", "-V"}); r.stdout != "" || r.code != 0 {
		t.Errorf("quiet version printed %q", r.stdout)
	}
}

// A signal stops Pico quietly, as it stops Composer, with the code the signal gives.
func TestASignalStopsTheCommandWithoutAnError(t *testing.T) {
	dir := installProject(t, map[string]any{"scripts": map[string]any{"wait": "sleep 1"}}, "library")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	r := runAppContext(t, ctx, []string{"run-script", "wait"}, inDir(dir))
	if r.code != 130 || strings.Contains(r.stderr, "Error") || strings.Contains(r.stderr, "context") {
		t.Errorf("code %d, stderr:\n%s", r.code, r.stderr)
	}
}

func TestErrorsShowABoxAndTheRunningCommandUsage(t *testing.T) {
	r := runApp(t, []string{"--nope"})
	want := "\n" +
		" ╭─ Error ─────────────────────────────╮\n" +
		" │ The \"--nope\" option does not exist. │\n" +
		" ╰─────────────────────────────────────╯\n" +
		"\n" +
		" Usage: pico list [options] [--] [<namespace>]\n" +
		" Run \"pico help list\" for all options.\n" +
		"\n"
	if r.code != 1 || r.stderr != want || r.stdout != "" {
		t.Fatalf("code %d\nstderr %q\nwant   %q", r.code, r.stderr, want)
	}
	if r := runApp(t, []string{"-q", "--nope"}); r.stderr != want {
		t.Errorf("quiet hid the error: %q", r.stderr)
	}
}

// The box wraps the text Pico prints, so a Composer command renamed to Pico keeps the frame aligned.
func TestErrorBoxesWrapTheRewordedText(t *testing.T) {
	var stderr bytes.Buffer
	out := &ui.IO{Err: &stderr, Verbosity: ui.Normal, Wording: PicoWording}
	a := &App{width: 60}
	a.renderError(out, errors.New(`You can run "composer config --no-plugins allow-plugins.acme/plugin [true|false]" to enable it`), nil)
	var widths []int
	for _, line := range strings.Split(strings.Trim(stderr.String(), "\n"), "\n") {
		widths = append(widths, utf8.RuneCountInString(line))
	}
	if !strings.Contains(stderr.String(), "pico config") || slices.Min(widths) != slices.Max(widths) {
		t.Errorf("box lines differ in width %v:\n%s", widths, stderr.String())
	}
}

// Every command Pico lists runs: Composer's 2.11.4 commands, the inherited ones and Pico's own.
func TestEveryCommandHasAHandler(t *testing.T) {
	app := New("1.2.3", "2026-11-09 12:00:00")
	for name, command := range app.registry.byName {
		if command.Run == nil {
			t.Errorf("%s has no handler", name)
		}
	}
	for _, name := range []string{"help", "list", "completion", "_complete", "self-update"} {
		if app.registry.byName[name] == nil {
			t.Errorf("%s is not registered", name)
		}
	}
	if r := runApp(t, []string{"global"}); !strings.Contains(r.stderr, `Not enough arguments (missing: "command-name").`) {
		t.Errorf("global's arguments are not validated: %q", r.stderr)
	}
}

func TestHelpDescribesCommands(t *testing.T) {
	for _, args := range [][]string{{"help", "install"}, {"install", "--help"}, {"i", "-h"}, {"help", "inst"}} {
		r := runApp(t, args)
		if r.code != 0 || !strings.HasPrefix(r.stdout, "\n  pico  install\n\n  Installs the project dependencies") {
			t.Errorf("%v: code %d, stdout %.80q, stderr %q", args, r.code, r.stdout, r.stderr)
		}
	}
	if r := runApp(t, []string{"help", "list", "extra"}); r.code != 0 {
		t.Errorf("help must ignore validation errors, got %d: %s", r.code, r.stderr)
	}
	if r := runApp(t, []string{"--help"}); !strings.Contains(r.stdout, "│ pico list [options] [--] [<namespace>] ") {
		t.Errorf("--help alone must describe list: %.200q", r.stdout)
	}
	if r := runApp(t, []string{"help", "--help"}); !strings.Contains(r.stdout, "│ pico help [options] [--] [<command_name>] ") {
		t.Errorf("help --help must describe help: %.200q", r.stdout)
	}
}

func TestListIsTheDefaultCommand(t *testing.T) {
	r := runApp(t, nil)
	if r.code != 0 || !strings.HasPrefix(r.stdout, "\n  Pico   1.2.3 2026-11-09 12:00:00   Composer-compatible PHP package manager\n\n  Usage  pico <command>") {
		t.Fatalf("code %d, stdout %.120q, stderr %q", r.code, r.stdout, r.stderr)
	}
	for _, want := range []string{
		"╭─ Dependencies ─",
		"│ depends               why              Shows which packages cause the gi… │",
		"│ about                                  Shows a short information about P… │",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("the command list misses %q:\n%s", want, r.stdout)
		}
	}
	if strings.Contains(r.stdout, "--working-dir") {
		t.Error("the command list must leave global options to help")
	}
}

func TestListRejectsUnknownFormats(t *testing.T) {
	r := runApp(t, []string{"list", "--format=yaml"})
	if r.code != 1 || !strings.Contains(r.stderr, `Unsupported format "yaml".`) {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
}

func TestUnknownCommandsSuggestAlternatives(t *testing.T) {
	r := runApp(t, []string{"instll"})
	if r.code != 1 || !strings.Contains(r.stderr, "│ Command \"instll\" is not defined. │\n") || !strings.Contains(r.stderr, "    install") {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	if strings.Contains(r.stderr, "Usage:") {
		t.Error("no command ran, so no synopsis is due")
	}
}

func TestWorkingDirectoryMustExist(t *testing.T) {
	r := runApp(t, []string{"-d", "/does/not/exist", "list"})
	if r.code != 1 || !strings.Contains(r.stderr, "Invalid working directory specified, /does/not/exist does not exist.") {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	dir := t.TempDir()
	if r := runApp(t, []string{"--working-dir=" + dir, "-vvv", "list", "--raw"}); r.code != 0 || r.chdir != dir || !strings.Contains(r.stderr, "Changed CWD to "+dir) {
		t.Errorf("code %d, chdir %q, stderr %q", r.code, r.chdir, r.stderr)
	}
}

func TestGlobalSwitchesSetTheEnvironment(t *testing.T) {
	r := runApp(t, []string{"--no-cache", "-vv", "list", "--raw"})
	if r.env["COMPOSER_CACHE_DIR"] == "" || r.env["SHELL_VERBOSITY"] != "2" {
		t.Errorf("env %v", r.env)
	}
	if r := runApp(t, []string{"-q", "list"}); r.env["SHELL_VERBOSITY"] != "-1" || r.stdout != "" {
		t.Errorf("quiet: env %v, stdout %q", r.env, r.stdout)
	}
	if r := runApp(t, []string{"list", "--raw"}, withEnv("SHELL_VERBOSITY", "-1")); r.stdout != "" {
		t.Errorf("SHELL_VERBOSITY=-1 did not silence output: %q", r.stdout)
	}
}

func TestColorsFollowTheTerminalAndSwitches(t *testing.T) {
	plain := runApp(t, []string{"list"})
	if strings.Contains(plain.stdout, "\x1b[") {
		t.Error("piped output has colors")
	}
	colored := runApp(t, []string{"list"}, withTerminals(), withEnv("TERM", "xterm-256color"))
	if !strings.Contains(colored.stdout, "\x1b[") {
		t.Error("terminal output has no colors")
	}
	if r := runApp(t, []string{"--no-ansi", "list"}, withTerminals(), withEnv("TERM", "xterm")); strings.Contains(r.stdout, "\x1b[") {
		t.Error("--no-ansi kept colors")
	}
	if r := runApp(t, []string{"--ansi", "list"}); !strings.Contains(r.stdout, "\x1b[") {
		t.Error("--ansi did not force colors")
	}
	if r := runApp(t, []string{"list"}, withTerminals(), withEnv("TERM", "xterm"), withEnv("NO_COLOR", "1")); strings.Contains(r.stdout, "\x1b[") {
		t.Error("NO_COLOR kept colors")
	}
}

func TestGitHubActionsGetAnErrorAnnotation(t *testing.T) {
	r := runApp(t, []string{"frobnicate"}, withEnv("GITHUB_ACTIONS", "true"))
	if !strings.HasPrefix(r.stdout, `::error ::Command "frobnicate" is not defined.`) {
		t.Errorf("stdout %q", r.stdout)
	}
	if r := runApp(t, []string{"frobnicate"}, withEnv("GITHUB_ACTIONS", "true"), withEnv("COMPOSER_TESTS_ARE_RUNNING", "1")); r.stdout != "" {
		t.Errorf("annotation written during tests: %q", r.stdout)
	}
}

// --profile starts each of Composer's lines with the memory in use and the time so far, the closing
// memory and time line too, as ConsoleIO::enableDebugging does.
func TestProfileReportsMemoryAndTime(t *testing.T) {
	r := runApp(t, []string{"--profile", "list", "--raw"})
	if !regexp.MustCompile(`(?m)^\[\d+\.\dMiB/\d+\.\d\ds\] Memory usage: [\d.]+MiB \(peak: [\d.]+MiB\), time: [\d.]+s$`).MatchString(r.stderr) {
		t.Errorf("stderr %q", r.stderr)
	}
	dir := t.TempDir()
	t.Chdir(dir)
	writeFile(t, filepath.Join(dir, "composer.json"), []byte(`{"name": "acme/app", "description": "An app", "license": "MIT", "require": {}}`))
	r = runApp(t, []string{"--profile", "validate"}, inDir(dir))
	if !regexp.MustCompile(`(?m)^\[\d+\.\dMiB/\d+\.\d\ds\] \./composer\.json is valid`).MatchString(r.stdout + r.stderr) {
		t.Errorf("validate's result lacks the prefix: %q", r.stdout+r.stderr)
	}
}

func TestExitErrorsKeepTheirCode(t *testing.T) {
	app := New("1.2.3", "")
	app.registry.byName["about"].Run = func(*Context) error { return &ExitError{Code: 5} }
	var stdout, stderr bytes.Buffer
	code := app.Run(context.Background(), &Env{Args: []string{"pico", "about"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr,
		Getenv: func(string) (string, bool) { return "", false }, Setenv: func(string, string) error { return nil }})
	if code != 5 || stderr.Len() != 0 {
		t.Errorf("code %d, stderr %q", code, stderr.String())
	}
	app.registry.byName["about"].Run = func(*Context) error { return &ExitError{Code: 300, Err: errors.New("boom")} }
	code = app.Run(context.Background(), &Env{Args: []string{"pico", "about"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr,
		Getenv: func(string) (string, bool) { return "", false }, Setenv: func(string, string) error { return nil }})
	if code != 255 || !strings.Contains(stderr.String(), "boom") {
		t.Errorf("code %d, stderr %q", code, stderr.String())
	}
}

func TestInteractionEndsWithoutATerminal(t *testing.T) {
	// "instll" has one alternative, so an interactive run would ask; piped stdin must fail at once instead.
	r := runApp(t, []string{"instll"}, func(e *Env, _ map[string]string) { e.StderrTerminal = true })
	if r.code != 1 || strings.Contains(r.stdout, "Do you want to run") {
		t.Errorf("code %d, stdout %q", r.code, r.stdout)
	}
	if r := runApp(t, []string{"instll"}, withTerminals(), withEnv("COMPOSER_NO_INTERACTION", "1")); strings.Contains(r.stdout, "Do you want to run") {
		t.Errorf("COMPOSER_NO_INTERACTION still asked: %q", r.stdout)
	}
}

func TestPicoWording(t *testing.T) {
	for text, want := range map[string]string{
		"Shows a short information about Composer":         "Shows a short information about Pico",
		"<info>php composer.phar install</info>":           "<info>pico install</info>",
		"use composer require instead":                     "use pico require instead",
		"Clears composer's internal package cache":         "Clears Pico's internal package cache",
		"Updates composer.phar to the latest version":      "Updates Pico to the latest version",
		"composer repo add bar composer https://x.org/bar": "pico repo add bar composer https://x.org/bar",
		"depends composer/composer":                        "depends composer/composer",
		"from composer.json and composer.lock":             "from composer.json and composer.lock",
		"set via the COMPOSER_NO_AUDIT=1 env var":          "set via the COMPOSER_NO_AUDIT=1 env var",
		"Read more at https://getcomposer.org/doc/":        "Read more at https://getcomposer.org/doc/",
		`c:\Users\<user>\AppData\Roaming\Composer`:         `c:\Users\<user>\AppData\Roaming\Composer`,
		"--type=composer-plugin":                           "--type=composer-plugin",
		"use `composer suggest` to see details":            "use `pico suggest` to see details",
	} {
		if got := PicoWording(text); got != want {
			t.Errorf("PicoWording(%q) = %q, want %q", text, got, want)
		}
	}
}

// --version draws the banner, still, above the version card only for a person at a color terminal. Forced
// colors on a pipe get the card with its tagline, and everything else Composer's line.
func TestVersionDrawsTheBannerOnlyForColorTerminals(t *testing.T) {
	terminal := []runOption{withTerminals(), withEnv("TERM", "xterm-256color")}
	cases := []struct {
		name    string
		args    []string
		options []runOption
		banner  bool
		card    bool
	}{
		{"terminal", []string{"--version"}, terminal, true, true},
		{"no interaction", []string{"-n", "--version"}, terminal, true, true},
		{"forced colors on a pipe", []string{"--ansi", "--version"}, nil, false, true},
		{"no ansi", []string{"--no-ansi", "--version"}, terminal, false, false},
		{"NO_COLOR", []string{"--ansi", "--version"}, append(terminal[:2:2], withEnv("NO_COLOR", "1")), false, true},
		{"narrow", []string{"--version"}, append(terminal[:2:2], withEnv("COLUMNS", "40")), false, true},
	}
	for _, c := range cases {
		r := runApp(t, c.args, c.options...)
		plain := ui.StripANSI(r.stdout)
		if got := strings.Contains(plain, "1.2.3  ·  picophp.dev"); got != c.banner || strings.Contains(r.stdout, "\x1b7") != c.banner {
			t.Errorf("%s: banner %v, want %v:\n%s", c.name, got, c.banner, plain)
		}
		for _, want := range []string{"╭─ Pico ─", "│ Version   1.2.3 ", "│ Targets   Composer " + release.ComposerVersion} {
			if strings.Contains(plain, want) != c.card {
				t.Errorf("%s: card line %q shown %v, want %v:\n%s", c.name, want, !c.card, c.card, plain)
			}
		}
		// The card wraps the tagline on a narrow terminal, so compare its words without borders or breaks.
		// The banner and the card share the tagline, so only the card's part counts.
		_, card, _ := strings.Cut(plain, "╭─ Pico")
		words := strings.Join(strings.Fields(strings.ReplaceAll(card, "│", "")), " ")
		if c.card && strings.Contains(words, banner.Tagline) == c.banner {
			t.Errorf("%s: the tagline belongs to the banner when there is one, to the card otherwise:\n%s", c.name, plain)
		}
		if c.name == "narrow" {
			for _, line := range strings.Split(plain, "\n") {
				if ansi.StringWidth(line) > 40 {
					t.Errorf("narrow: line %q is wider than the 40-column terminal", line)
				}
			}
		}
		if !c.card && !strings.HasPrefix(plain, "Pico version 1.2.3 ") {
			t.Errorf("%s: %q, want Composer's line", c.name, plain)
		}
	}
	if r := runApp(t, []string{"-q", "--version"}, terminal...); r.stdout != "" {
		t.Errorf("quiet version printed %q", r.stdout)
	}
}

// init, create-project and about play the banner only for a person at a color terminal who can skip it:
// never piped, with --no-ansi, with -n or with NO_COLOR, and create-project checks its arguments first.
func TestCommandsShowTheBannerOnlyToAPerson(t *testing.T) {
	terminal := []runOption{withTerminals(), withEnv("TERM", "xterm-256color")}
	commands := [][]string{{"about"}, {"init"}, {"create-project", "--ask"}}
	cases := []struct {
		name    string
		args    []string
		options []runOption
	}{
		{"piped", nil, nil},
		{"no ansi", []string{"--no-ansi"}, terminal},
		{"no interaction", []string{"-n"}, terminal},
		{"NO_COLOR", nil, append(terminal[:2:2], withEnv("NO_COLOR", "1"))},
	}
	for _, command := range commands {
		for _, c := range cases {
			if command[0] == "init" && c.options != nil && !slices.Contains(c.args, "-n") {
				// Interactive init asks its questions here; the gate is the one about takes.
				continue
			}
			r := runApp(t, append(slices.Clone(command), c.args...), append(c.options, inDir(t.TempDir()))...)
			if out := r.stdout + r.stderr; strings.Contains(out, "\x1b7") || strings.Contains(out, "·  picophp.dev") {
				t.Errorf("%s %s: the banner showed:\n%s", command[0], c.name, ui.StripANSI(out))
			}
		}
	}
	r := runApp(t, []string{"about"}, append(terminal, inDir(t.TempDir()))...)
	if !strings.Contains(r.stdout, "\x1b7") || !strings.Contains(ui.StripANSI(r.stdout), "·  picophp.dev") {
		t.Errorf("about at a terminal: no banner:\n%s", ui.StripANSI(r.stdout))
	}
	r = runApp(t, []string{"create-project", "--ask"}, append(terminal, inDir(t.TempDir()))...)
	if strings.Contains(r.stdout, "\x1b7") || !strings.Contains(r.stderr, "Not enough arguments") {
		t.Errorf("create-project --ask without a package: want the error before any banner:\n%s\n%s", ui.StripANSI(r.stdout), r.stderr)
	}
}

// In a color terminal, Pico reports its status with OSC 7501 as Composer does: working at the start, then
// done or error, with the variable set to off for child processes while the command runs.
func TestTerminalStatus(t *testing.T) {
	const working, done, failed = "\x1b]7501;state=working:app=composer\x1b\\", "\x1b]7501;state=done:app=composer\x1b\\", "\x1b]7501;state=error:app=composer\x1b\\"
	var during string
	r := runApp(t, []string{"list"}, withTerminals(), withEnv("TERM", "xterm-256color"), func(e *Env, vars map[string]string) {
		write := e.Stdout
		e.Stdout = writerFunc(func(p []byte) (int, error) {
			during = vars["COMPOSER_TERMINAL_STATUS"]
			return write.Write(p)
		})
	})
	if r.code != 0 || !strings.HasPrefix(r.stderr, working) || !strings.HasSuffix(r.stderr, done) {
		t.Errorf("list: code %d, stderr %q", r.code, r.stderr)
	}
	if _, set := r.env["COMPOSER_TERMINAL_STATUS"]; during != "off" || (set && r.env["COMPOSER_TERMINAL_STATUS"] != "") {
		t.Errorf("COMPOSER_TERMINAL_STATUS was %q while running and %q after", during, r.env["COMPOSER_TERMINAL_STATUS"])
	}

	r = runApp(t, []string{"list", "--unknown"}, withTerminals(), withEnv("TERM", "xterm-256color"))
	if r.code != 1 || !strings.HasPrefix(r.stderr, working+failed) {
		t.Errorf("failure: code %d, stderr %q", r.code, r.stderr)
	}
	for name, option := range map[string]runOption{
		"off":       withEnv("COMPOSER_TERMINAL_STATUS", "off"),
		"no-ansi":   func(e *Env, _ map[string]string) { e.Args = append(e.Args, "--no-ansi") },
		"piped":     func(e *Env, _ map[string]string) { e.StderrTerminal = false },
		"quiet":     func(e *Env, _ map[string]string) { e.Args = append(e.Args, "-q") },
		"_complete": func(e *Env, _ map[string]string) { e.Args = []string{"pico", "_complete", "-n"} },
	} {
		if r := runApp(t, []string{"list"}, withTerminals(), withEnv("TERM", "xterm-256color"), option); strings.Contains(r.stderr, "\x1b]7501") {
			t.Errorf("%s: stderr %q", name, r.stderr)
		}
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// At -vvv a color terminal gets the box, whose usage lines Pico wraps at spaces so the terminal never splits a word.
func TestBoxedErrorUsageWrapsAtWordsOnANarrowColorTerminal(t *testing.T) {
	r := runApp(t, []string{"require", "--zz", "-vvv"}, withTerminals(), withEnv("TERM", "xterm-256color"), withEnv("COLUMNS", "40"))
	want := "\n" +
		" Usage: pico require [options] [--]\n" +
		"        [<packages>...]\n" +
		" Run \"pico help require\" for all\n" +
		" options.\n"
	if got := ansi.Strip(r.stderr); r.code != 1 || !strings.Contains(got, want) {
		t.Errorf("code %d, stderr:\n%s\nwant:\n%s", r.code, got, want)
	}
}

func TestErrorsAreCardsOnAColorTerminal(t *testing.T) {
	r := runApp(t, []string{"install", "--bogus"}, withTerminals(), withEnv("TERM", "xterm-256color"))
	got := ansi.Strip(r.stderr)
	if r.code != 1 || !strings.Contains(got, "  ╭─ ✗ ") || !strings.Contains(got, "› pico help install") {
		t.Errorf("code %d, stderr:\n%s", r.code, got)
	}
	if strings.Contains(got, "Usage:") {
		t.Errorf("the usage belongs in the card's Try section:\n%s", got)
	}
}

// A color terminal gets Pico's wording; a pipe keeps Composer's sentence.
func TestCommonErrorsInPicoWords(t *testing.T) {
	noLock := t.TempDir()
	writeFile(t, filepath.Join(noLock, "composer.json"), []byte(`{"require":{}}`))
	badJSON := t.TempDir()
	writeFile(t, filepath.Join(badJSON, "composer.json"), []byte(`{"require":{}`))
	cases := []struct {
		args            []string
		title, composer string
	}{
		{[]string{"install", "--bogus"}, "There's no --bogus option", `The "--bogus" option does not exist.`},
		{[]string{"frobnicate"}, "Pico has no frobnicate command", `Command "frobnicate" is not defined.`},
		{[]string{"install", "--frozen"}, "The lock files are out of date", "cannot be used for a frozen install"},
		{[]string{"install"}, "composer.json isn't valid JSON", "does not contain valid JSON"},
		{[]string{"install"}, "No pico.yaml here", "could not find a composer.json file"},
	}
	dirs := []string{"", "", noLock, badJSON, t.TempDir()}
	for i, c := range cases {
		if dirs[i] != "" {
			t.Chdir(dirs[i])
		}
		terminal := ansi.Strip(runApp(t, c.args, withTerminals(), withEnv("TERM", "xterm-256color")).stderr)
		if !strings.Contains(terminal, "╭─ ✗ "+c.title) || strings.Contains(terminal, c.composer) {
			t.Errorf("%v on a terminal:\n%s", c.args, terminal)
		}
		if plain := runApp(t, c.args).stderr; !strings.Contains(plain, c.composer) || strings.Contains(plain, c.title) {
			t.Errorf("%v piped:\n%s", c.args, plain)
		}
	}
}
