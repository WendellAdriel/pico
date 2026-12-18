package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/charmbracelet/x/term"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/phpinstall"
	"github.com/WendellAdriel/pico/internal/ui"
)

// startedAsPHP reports whether Pico runs as the php shim, through a link named php.
func startedAsPHP() bool {
	return len(os.Args) > 0 && filepath.Base(os.Args[0]) == "php"
}

// runShim runs the PHP the working folder chooses, as Pico commands do, with every argument, stdin and
// the exit code passing through. It never downloads: without a PHP to run it shows what to install and
// exits 127, as a shell does for a missing command.
func runShim() int {
	getenv := os.LookupEnv
	m, err := phpinstall.Local(getenv)
	if err != nil {
		// Without HOME there are no builds to choose, so php runs as it would without Pico.
		if php := phpinstall.SystemPHP(phpinstall.ShimDir(getenv), getenv); php != "" {
			return execPHP(php, os.Environ())
		}
		return shimFailure("pico: "+err.Error(), ui.Card{Tone: ui.ToneError, Title: "Pico cannot find its PHP builds", Body: []string{ui.Escape(err.Error())}})
	}
	dir, err := os.Getwd()
	if err != nil {
		return shimFailure("pico: "+err.Error(), ui.Card{Tone: ui.ToneError, Title: ui.Escape(err.Error())})
	}
	r, err := m.Resolve(dir, phpinstall.ShimDir(getenv), getenv)
	if err != nil {
		return shimFailure("pico: "+err.Error(), ui.Card{Tone: ui.ToneError, Title: "Pico cannot tell which PHP to run", Body: []string{ui.Escape(err.Error())}})
	}
	if r.Missing {
		install := "pico php install " + r.Line()
		if r.Set != phpinstall.Sets[0] {
			install += " --set " + r.Set
		}
		return shimFailure(fmt.Sprintf("pico: PHP %s (%s) is not installed. %s chooses it. Run \"%s\".", r.Line(), r.Set, filepath.Base(r.File), install),
			ui.Card{Tone: ui.ToneError, Title: ui.Escape("PHP " + r.Line() + " · " + r.Set + " is not installed"),
				Body: []string{ui.Escape(filepath.Base(r.File) + " chooses it. The php command never downloads PHP.")}, Try: []string{install}})
	}
	if r.Binary == "" || fsutil.IsSelf(r.Binary) {
		return shimFailure("pico: no PHP to run. Install one with \"pico php install 8.4\" and choose it with \"pico php use 8.4\".",
			ui.Card{Tone: ui.ToneError, Title: "No PHP to run", Body: []string{"Pico has no PHP chosen, and there is no other php on your PATH."},
				Try: []string{"pico php install 8.4", "pico php use 8.4"}})
	}
	path, _ := getenv("PATH")
	return execPHP(r.Binary, withEnv(os.Environ(), m.RunEnv(r, path)))
}

// withEnv is environ with set's variables in place of the ones it had: getenv returns the first match,
// so an appended copy would lose to a PHPRC the user exported.
func withEnv(environ []string, set map[string]string) []string {
	out := make([]string, 0, len(environ)+len(set))
	for _, kv := range environ {
		if key, _, _ := strings.Cut(kv, "="); set[key] == "" {
			out = append(out, kv)
		}
	}
	for key, value := range set {
		out = append(out, key+"="+value)
	}
	return out
}

// execPHP replaces the shim with php. When that fails it exits 126, as a shell does for a command it
// found but cannot run.
func execPHP(php string, environ []string) int {
	args := append([]string{php}, os.Args[1:]...)
	err := syscall.Exec(php, args, environ) // #nosec G204 G702 -- the PHP the user chose, with their arguments.
	shimFailure("pico: "+php+": "+err.Error(), ui.Card{Tone: ui.ToneError, Title: "Pico cannot run " + ui.Escape(php), Body: []string{ui.Escape(err.Error())}})
	return 126
}

// shimFailure prints card on a color terminal and plain otherwise, then exits 127.
func shimFailure(plain string, card ui.Card) int {
	terminal := term.IsTerminal(os.Stderr.Fd())
	if !ui.ColorSupported(terminal, os.LookupEnv) {
		fmt.Fprintln(os.Stderr, plain)
		return 127
	}
	width := 80
	if w, _, err := term.GetSize(os.Stderr.Fd()); err == nil && w > 0 {
		width = w
	}
	fmt.Fprint(os.Stderr, "\n"+card.Render(width-1, false, true)+"\n\n")
	return 127
}
