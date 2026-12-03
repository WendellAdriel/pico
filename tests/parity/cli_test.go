package parity

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/cli"
	"github.com/WendellAdriel/pico/internal/release"
)

// cliCases are the global option, help, and list command lines that Pico must answer as Composer does.
var cliCases = [][]string{
	{},
	{"list"},
	{"list", "--raw"},
	{"list", "--format=json"},
	{"list", "--format=xml"},
	{"list", "--format=md"},
	{"list", "--format=json", "--short"},
	{"list", "--format=xml", "--short"},
	{"list", "--format=md", "--short"},
	{"list", "--format=yaml"},
	{"list", "foo"},
	{"list", "--", "--raw"},
	{"list", "extra", "more"},
	{"help"},
	{"help", "install"},
	{"help", "inst"},
	{"help", "install", "--raw"},
	{"help", "install", "--format=json"},
	{"help", "require", "--format=json"},
	{"help", "require", "--format=xml"},
	{"help", "require", "--format=md"},
	{"help", "install", "--format=xml"},
	{"help", "install", "--format=md"},
	{"help", "depends", "--format=md"},
	{"help", "help", "--format=xml"},
	{"help", "list", "--format=json"},
	{"help", "list", "extra"},
	{"help", "nope"},
	{"help", "--help"},
	{"install", "--help"},
	{"i", "-h"},
	{"-h"},
	{"--help"},
	{"--nope"},
	{"-q", "--nope"},
	{"-q", "list"},
	{"-qn", "list", "--raw"},
	{"-v", "list", "--raw"},
	{"--no-ansi", "list"},
	{"--no-plugins", "--no-scripts", "--no-cache", "list", "--raw"},
	{"about", "extra"},
	{"re"},
	{"instll"},
	{"-d", "/does/not/exist", "list"},
	{"--working-dir=/does/not/exist"},
}

func TestCLIMatchesComposer(t *testing.T) {
	oracle := pinnedOracle(t)
	oracle.Env = append(oracle.Env, "COLUMNS=80")
	pico := buildPico(t)
	project := t.TempDir()
	for _, args := range cliCases {
		t.Run(strings.Join(append([]string{"composer"}, args...), " "), func(t *testing.T) {
			oracle := oracle
			oracle.Home = t.TempDir()
			want := mustRun(t, oracle, project, args)
			picoOracle := Oracle{PHP: pico, Home: oracle.Home, Env: oracle.Env}
			got, err := picoOracle.runBinary(context.Background(), project, args...)
			if err != nil {
				t.Fatal(err)
			}
			if got.ExitCode != want.ExitCode {
				t.Errorf("exit code %d, Composer %d", got.ExitCode, want.ExitCode)
			}
			// After an error Composer may have printed part of the list; Pico prints only the error.
			stdoutDiffers := want.ExitCode == 0 && (got.Stdout == "") != (want.Stdout == "")
			if stdoutDiffers || (got.Stderr == "") != (want.Stderr == "") {
				t.Errorf("output streams differ:\n pico     stdout %.80q stderr %.80q\n composer stdout %.80q stderr %.80q",
					got.Stdout, got.Stderr, want.Stdout, want.Stderr)
			}
			if !machineOutput(args) {
				return
			}
			normalize := newNormalizer(oracle.Phar, pico)
			compareText(t, "stdout", withoutPicoOptions(normalize.apply(got.Stdout)), picoWording(normalize.apply(want.Stdout)))
		})
	}
}

// picoWording applies Pico's wording to Composer's output. JSON writes line breaks as \n, so each one
// becomes a real break while the wording runs, to keep the word boundary after it.
func picoWording(text string) string {
	text = strings.ReplaceAll(text, `\n`, "\x01\n")
	return strings.ReplaceAll(cli.PicoWording(text), "\x01\n", `\n`)
}

// withoutPicoOptions removes the options, aliases and commands Pico adds to Composer's from every help and list format.
func withoutPicoOptions(text string) string {
	for _, name := range cli.PicoOptionNames() {
		option := regexp.QuoteMeta("--" + name)
		for _, pattern := range []string{
			`(?m)^ +` + option + ` .*\n`,                                         // txt
			` \[` + option + `(?: [A-Z-]+)?\]`,                                   // synopsis
			`"` + regexp.QuoteMeta(name) + `":\{"name":"` + option + `"[^}]*\},`, // json
			`\n *<option name="` + option + `"(?s:.*?)</option>`,                 // xml
			"(?s)#### `" + option + "`\n.*?\\* Default: [^\n]*\n\n",              // md
		} {
			text = regexp.MustCompile(pattern).ReplaceAllString(text, "")
		}
	}
	for _, name := range cli.PicoCommandNames() {
		quoted := regexp.QuoteMeta(name)
		for _, pattern := range []string{
			`(?m)^` + quoted + ` +.*\n`,                                                    // raw
			`,\{"name":"` + quoted + `",.*?"hidden":(?:true|false)\}`, `,"` + quoted + `"`, // json command, namespace list
			`\n *<command id="` + quoted + `" (?s:.*?)</command>`, `\n *<command>` + quoted + `</command>`, // xml
			"\\* \\[`" + quoted + "`\\]\\(#" + quoted + "\\)\n",      // md index
			"(?s)`" + quoted + "`\n-+\n.*?(?:\n`[^`\n]+`\n-+\n|\\z)", // md section, up to the next one
		} {
			text = regexp.MustCompile(pattern).ReplaceAllStringFunc(text, keepNextSection)
		}
	}
	for command, aliases := range cli.PicoAliases() {
		for _, alias := range aliases {
			quoted := regexp.QuoteMeta(alias)
			for _, pattern := range []string{
				`"` + quoted + `",`, `,"` + quoted + `"(\])`, // json namespace list, then usage list
				`\n *<(?:usage|command)>` + quoted + `</(?:usage|command)>`,            // xml
				"\\* \\[`" + quoted + "`\\]\\(#" + regexp.QuoteMeta(command) + "\\)\n", // md index
				"\\* `" + quoted + "`\n", // md usage
			} {
				text = regexp.MustCompile(pattern).ReplaceAllString(text, "$1")
			}
		}
	}
	return text
}

// mdHeading is the heading of the markdown section a removed command's section ran into.
var mdHeading = regexp.MustCompile("\n(`[^`\n]+`\n-+\n)$")

// keepNextSection drops a removed match but keeps the next command's markdown heading, which the section
// pattern has to reach to know where the removed section ends.
func keepNextSection(match string) string {
	if m := mdHeading.FindStringSubmatch(match); m != nil && !strings.HasPrefix(match, "\n") {
		return m[1]
	}
	return ""
}

// machineOutput reports whether a command line asks for a format that scripts read. People read the
// rest, which Pico lays out and words its own way (decision 0001).
func machineOutput(args []string) bool {
	// After "--" every word is an argument, so "list -- --raw" names a namespace.
	if end := slices.Index(args, "--"); end >= 0 {
		args = args[:end]
	}
	return slices.ContainsFunc(args, func(arg string) bool {
		return arg == "--raw" || arg == "--format=json" || arg == "--format=xml" || arg == "--format=md"
	})
}

// TestVersionDiffersOnPurpose records decision 0003: Pico prints its own version line and no PHP line.
func TestVersionDiffersOnPurpose(t *testing.T) {
	pico := buildPico(t)
	got, err := Oracle{PHP: pico, Home: t.TempDir()}.runBinary(context.Background(), t.TempDir(), "--version")
	if err != nil {
		t.Fatal(err)
	}
	if got.ExitCode != 0 || got.Stderr != "" || !regexp.MustCompile(`^Pico version \S+( \S+ \S+)?\n$`).MatchString(got.Stdout) {
		t.Errorf("exit %d, stdout %q, stderr %q", got.ExitCode, got.Stdout, got.Stderr)
	}
}

func TestReleaseNamesThePinnedComposer(t *testing.T) {
	root, err := RootDir()
	if err != nil {
		t.Fatal(err)
	}
	pin, err := LoadPin(filepath.Join(root, "tests", "parity", "COMPOSER_PIN.json"))
	if err != nil {
		t.Fatal(err)
	}
	if release.ComposerVersion != pin.Version {
		t.Errorf("release.ComposerVersion is %s, the pin is %s", release.ComposerVersion, pin.Version)
	}
}

func buildPico(t *testing.T) string {
	t.Helper()
	root, err := RootDir()
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "pico")
	if os.PathSeparator == '\\' {
		binary += ".exe"
	}
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "./cmd/pico") // #nosec G204 -- builds this repository.
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build pico: %v\n%s", err, out)
	}
	return binary
}

// runBinary runs a program directly, with the same isolated environment as the Composer oracle.
func (o Oracle) runBinary(ctx context.Context, dir string, args ...string) (Result, error) {
	cmd := exec.CommandContext(ctx, o.PHP, args...) // #nosec G204 -- the binary was built by the test.
	cmd.Dir = dir
	cmd.Env = append(o.isolatedEnv(), o.Env...)
	cmd.Stdin = strings.NewReader(o.Stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	result := Result{Stdout: stdout.String(), Stderr: stderr.String()}
	if cmd.ProcessState == nil {
		return result, err
	}
	result.Ran, result.ExitCode = true, cmd.ProcessState.ExitCode()
	return result, nil
}

// normalizer removes the differences Pico keeps on purpose: its name and version, its own path,
// and the PHP file and line Symfony names for errors that are not console errors.
type normalizer struct {
	replacer *strings.Replacer
}

var (
	composerHeader = regexp.MustCompile(`(?s)\A {3}______\n.*?\nComposer version \S+ \S+ \S+\n`)
	picoHeader     = regexp.MustCompile(`\APico version \S+(?: \S+ \S+)?\n`)
	markdownTitle  = regexp.MustCompile(`\A(?:Composer|Pico) \S+\n=+\n`)
	phpLocation    = regexp.MustCompile(`(?m)^In \S+\.php line \d+:\n`)
	completionName = regexp.MustCompile(`bash_completion\.d(\\?/)[A-Za-z0-9._-]+`)
)

func newNormalizer(phar, pico string) normalizer {
	// Both programs name themselves in help examples; the wording rewrite turns Composer's into "pico".
	// JSON escapes slashes, and on Windows the backslashes of a path too.
	jsonPath := func(p string) string {
		return strings.ReplaceAll(strings.ReplaceAll(p, `\`, `\\`), "/", `\/`)
	}
	return normalizer{strings.NewReplacer(
		jsonPath(phar), "pico", jsonPath(pico), "pico",
		phar, "pico", pico, "pico",
		`\/`, "/",
		`"name":"Composer","version":"`+release.ComposerVersion+`"`, `"name":"<app>","version":"<version>"`,
		`name="Composer" version="`+release.ComposerVersion+`"`, `name="<app>" version="<version>"`,
	)}
}

func (n normalizer) apply(text string) string {
	text = composerHeader.ReplaceAllString(text, "<header>\n")
	text = picoHeader.ReplaceAllString(text, "<header>\n")
	text = markdownTitle.ReplaceAllString(text, "<title>\n")
	text = phpLocation.ReplaceAllString(text, "")
	text = regexp.MustCompile(`"name":"Pico","version":"[^"]*"`).ReplaceAllString(text, `"name":"<app>","version":"<version>"`)
	text = regexp.MustCompile(`name="Pico" version="[^"]*"`).ReplaceAllString(text, `name="<app>" version="<version>"`)
	text = n.replacer.Replace(text)
	return completionName.ReplaceAllString(text, "bash_completion.d$1<name>")
}

func compareText(t *testing.T, label, got, want string) {
	t.Helper()
	if got == want {
		return
	}
	gotLines, wantLines := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := 0; i < max(len(gotLines), len(wantLines)); i++ {
		var g, w string
		if i < len(gotLines) {
			g = gotLines[i]
		}
		if i < len(wantLines) {
			w = wantLines[i]
		}
		if g != w {
			// Show the text around the first difference, since JSON output is one long line.
			at := 0
			for at < min(len(g), len(w)) && g[at] == w[at] {
				at++
			}
			from := max(at-60, 0)
			t.Errorf("%s differs at line %d, byte %d:\n pico:     %q\n composer: %q", label, i+1, at+1,
				g[from:min(len(g), at+60)], w[from:min(len(w), at+60)])
			return
		}
	}
}
