package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// globalPrefix is the "global" GlobalCommand removes from the command line: the first word that starts it.
var globalPrefix = lazyregexp.New(`\bg(?:l(?:o(?:b(?:a(?:l)?)?)?)?)?\b`)

// runGlobal is GlobalCommand::run: it changes to COMPOSER_HOME and runs the rest of the command line there,
// without the COMPOSER variable, as a new run of the application.
func runGlobal(c *Context) error {
	// Composer has created its home by now, as loading the application's plugins builds its config.
	config, err := c.createConfig(getwd(c.Env))
	if err != nil {
		return err
	}
	line := c.Input.String()
	if len(positionalWords(line)) < 2 {
		return consoleErrorf(`Not enough arguments (missing: "command-name").`)
	}
	if composer, set := c.Env.Getenv("COMPOSER"); set && composer != "" {
		_ = c.Env.Unsetenv("COMPOSER")
	}
	value, err := config.Get("home", 0)
	if err != nil {
		return err
	}
	home := phpjson.ToString(value)
	if !fsutil.IsDir(home) {
		if err := os.MkdirAll(home, 0o777); err != nil || !fsutil.IsDir(home) { // #nosec G301 -- PHP's mkdir default; the umask applies.
			return errors.New("Could not create home directory")
		}
	}
	shown := shortPath(c, home)
	if err := c.Env.Chdir(home); err != nil {
		return fmt.Errorf(`Could not switch to home directory "%s"`, home)
	}
	tokens, err := tokenizeStringInput(globalPrefix.ReplaceAllStringFunc(line, replaceFirst()))
	if err != nil {
		return err
	}
	if drawsReports(c.IO) {
		c.IO.WriteHeader(globalHeader(shown, tokens))
	} else {
		c.IO.WriteError("<info>Changed current directory to " + home + "</info>")
	}
	c.IO.Global = true
	var running *Command
	code, err := c.App.runComposer(c.Ctx, &Input{tokens: tokens}, c.IO, c.Env, &running)
	if err != nil {
		return err
	}
	if code != 0 {
		return &ExitError{Code: code}
	}
	if drawsReports(c.IO) && running != nil && slices.Contains([]string{"require", "install", "update"}, running.Name) {
		if card, ok := globalBinariesCard(c, home, shown, tokens); ok {
			ui.Report(c.IO, ui.Normal, ui.Notice{Card: card})
		}
	}
	return nil
}

// globalBinariesCard tells to add the global bin-dir to PATH when it is missing there and the run's
// packages, the required ones for require, have binaries in it.
func globalBinariesCard(c *Context, home, shownHome string, tokens []string) (ui.Card, bool) {
	config, err := c.createConfig(home)
	if err != nil {
		return ui.Card{}, false
	}
	binValue, _ := config.Get("bin-dir", 0)
	vendorValue, _ := config.Get("vendor-dir", 0)
	binDir, vendorDir := absoluteIn(home, phpjson.ToString(binValue)), absoluteIn(home, phpjson.ToString(vendorValue))
	path, _ := c.Env.Getenv("PATH")
	for _, dir := range filepath.SplitList(path) {
		if samePath(dir, binDir) {
			return ui.Card{}, false
		}
	}
	data, err := os.ReadFile(filepath.Join(vendorDir, "composer", "installed.json")) // #nosec G304 -- the global project's installed.json.
	if err != nil {
		return ui.Card{}, false
	}
	var installed struct {
		Packages []struct {
			Name string   `json:"name"`
			Bin  []string `json:"bin"`
		} `json:"packages"`
	}
	if json.Unmarshal(data, &installed) != nil {
		return ui.Card{}, false
	}
	var required []string
	if words := positionalWords(strings.Join(tokens, " ")); len(words) > 1 && strings.HasPrefix("require", words[0]) {
		for _, word := range words[1:] {
			required = append(required, strings.ToLower(requirementName.ReplaceAllString(word, "$1")))
		}
	}
	var names []string
	for _, pkg := range installed.Packages {
		if len(pkg.Bin) > 0 && (required == nil || slices.Contains(required, strings.ToLower(pkg.Name))) {
			names = append(names, pkg.Name)
		}
	}
	if len(names) == 0 {
		return ui.Card{}, false
	}
	shown := shortPath(c, binDir)
	if rel, err := filepath.Rel(home, binDir); err == nil && filepath.IsLocal(rel) {
		shown = shownHome + "/" + filepath.ToSlash(rel)
	}
	whose := names[0] + "'s binaries"
	if len(names) > 1 {
		whose = "the binaries of " + strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
	}
	return ui.Card{Tone: ui.ToneNote, Title: "Global binaries", Body: []string{ui.Escape("Add " + shown + " to your PATH to run " + whose + " anywhere.")}}, true
}

// absoluteIn is path made absolute against dir.
func absoluteIn(dir, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(dir, path)
}

// samePath reports whether a and b name the same folder, through symlinks too.
func samePath(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	realA, okA := fsutil.Realpath(a)
	realB, okB := fsutil.Realpath(b)
	return okA && okB && realA == realB
}

// replaceFirst returns a ReplaceAllStringFunc callback that removes only the first match, as preg_replace
// with a limit of one does.
func replaceFirst() func(string) string {
	done := false
	return func(match string) string {
		if done {
			return match
		}
		done = true
		return ""
	}
}

// positionalWords are the words of line that are not options, as GlobalCommand::run counts them.
func positionalWords(line string) []string {
	var words []string
	for _, word := range strings.Fields(line) {
		if word[0] != '-' {
			words = append(words, word)
		}
	}
	return words
}

// globalHeader is the one header of a global run: the inner command as typed, the home and its arguments.
func globalHeader(home string, tokens []string) string {
	words := positionalWords(strings.Join(tokens, " "))
	detail := home
	if len(words) > 1 {
		detail += " · " + strings.Join(words[1:], " ")
	}
	command := "global"
	if len(words) > 0 {
		command += " " + words[0]
	}
	return ui.Header("pico", command, detail)
}
