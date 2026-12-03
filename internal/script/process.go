package script

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// TimeoutError is Symfony's ProcessTimedOutException.
type TimeoutError struct {
	Command string
	Timeout int
}

func (e *TimeoutError) Error() string {
	return `The process "` + e.Command + `" exceeded the timeout of ` + strconv.Itoa(e.Timeout) + " seconds."
}

// Card explains the timeout in Pico's words.
func (e *TimeoutError) Card() ui.Card {
	return ui.Card{Tone: ui.ToneError, Title: "A script ran longer than " + strconv.Itoa(e.Timeout) + " seconds", Body: []string{
		ui.Escape(e.Command),
		"Raise process-timeout, run it with --timeout=0, or add Composer\\Config::disableProcessTimeout before it.",
	}}
}

// run executes a shell listener and turns a failure into an ExecutionError, as doDispatch does.
func (d *Dispatcher) run(e *Event, callable, commandline string) error {
	code, err := d.execute(commandline)
	if err != nil {
		return err
	}
	if code == 0 {
		return nil
	}
	// A binary run with exec reports its own failure; a terminal shows nothing more.
	if e.Name == ExecEvent && d.IO.DrawsCards() {
		return &ExecutionError{Code: code, Event: e.Name, Script: callable}
	}
	notice := ui.Failure("<error>Script "+callable+" handling the "+e.Name+" event returned with error code "+strconv.Itoa(code)+"</error>",
		"Script failed with exit code "+strconv.Itoa(code), ui.Escape(callable)+" ran for "+ui.Escape(e.Name)+".")
	d.IO.Notify(ui.Quiet, d.withOutcome(notice, e))
	return &ExecutionError{Code: code, Event: e.Name, Script: callable}
}

// withOutcome adds to a failure card what the failed lifecycle event leaves and how to run without
// scripts.
func (d *Dispatcher) withOutcome(notice ui.Notice, e *Event) ui.Notice {
	outcome := failureOutcome(e)
	if outcome == "" {
		return notice
	}
	notice.Card.Body = append(notice.Card.Body, outcome)
	if d.Retry != "" {
		notice = notice.WithTry(ui.Escape(d.Retry))
	}
	return notice
}

// failureOutcome says what the command leaves when a listener of e, or of the event that led to it, fails;
// it is "" for a script the user runs.
func failureOutcome(e *Event) string {
	for e.Originating != nil {
		e = e.Originating
	}
	switch e.Name {
	case "pre-install-cmd", "pre-update-cmd":
		return "It ran before any change, so nothing changed."
	case "post-install-cmd", "post-update-cmd", "post-autoload-dump":
		return "It ran after the changes, which stay in place."
	case "pre-operations-exec", "pre-autoload-dump", "pre-package-install", "post-package-install",
		"pre-package-update", "post-package-update", "pre-package-uninstall", "post-package-uninstall":
		return "The command stopped partway, and the changes made before it stay in place."
	}
	return ""
}

// execute is ProcessExecutor::executeTty for a shell command line: a child gets the terminal when the run
// is interactive on one, and otherwise its output passes through Pico's output.
func (d *Dispatcher) execute(commandline string) (int, error) {
	if d.IO.Verbosity >= ui.Debug {
		d.IO.WriteError("Executing command (CWD): " + passwordArgument.ReplaceAllString(transport.Sanitize(commandline), "--password '***' "))
	}
	windows := runtime.GOOS == "windows"
	if windows {
		commandline = d.windowsExecutable(commandline)
	}
	prepared, err := replacePlaceholders(commandline, d.Env.Lookup, windows)
	if err != nil {
		return 0, err
	}
	env := d.Env.List()
	cmd := shellCommand(prepared, &env)
	cmd.Dir = d.Dir
	cmd.Env = env

	resume := d.IO.Pause()
	defer resume()
	if d.Interactive && d.Terminal && !windows {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = d.Stdin, d.Stdout, d.Stderr
	} else {
		if d.Interactive {
			cmd.Stdin = d.Stdin
		}
		cmd.Stdout = rawWriter{write: d.IO.WriteRaw}
		cmd.Stderr = rawWriter{write: d.IO.WriteErrorRaw}
	}
	// Like Symfony's wait, the run ends with the shell even when a child it started keeps the output open.
	cmd.WaitDelay = 250 * time.Millisecond
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	var expired <-chan time.Time
	if d.Timeout > 0 {
		timer := time.NewTimer(time.Duration(d.Timeout) * time.Second)
		defer timer.Stop()
		expired = timer.C
	}
	var canceled <-chan struct{}
	if d.Ctx != nil {
		canceled = d.Ctx.Done()
	}
	select {
	case err = <-waited:
	case <-canceled:
		// Ctrl-C reaches the child from the terminal; any other signal ends Composer at once, so Pico passes it on.
		if cause := (SignalCause{}); !errors.As(context.Cause(d.Ctx), &cause) || cause.Signal != os.Interrupt {
			stop(cmd.Process, cause.Signal)
		}
		<-waited //nolint:errcheck // The signal ends the process with an error, as expected.
		return 0, d.Ctx.Err()
	case <-expired:
		// Process::stop(0) sends SIGTERM and kills at once.
		terminate(cmd.Process)
		<-waited //nolint:errcheck // The kill ends the process with an error, as expected.
		return 0, &TimeoutError{Command: commandline, Timeout: d.Timeout}
	}
	if d.Ctx != nil && d.Ctx.Err() != nil {
		return 0, d.Ctx.Err()
	}
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		return 0, err
	}
	return exitCode(cmd.ProcessState), nil
}

var passwordArgument = regexp.MustCompile(`--password (.*[^\\]') `)

// rawWriter passes a child's output to Pico's output, which hides it under --quiet as Composer does.
type rawWriter struct{ write func(string) }

func (w rawWriter) Write(p []byte) (int, error) {
	w.write(string(p))
	return len(p), nil
}

// exitCode is Symfony's exit code: 128 plus the signal for a child a signal ended.
func exitCode(state *os.ProcessState) int {
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal())
	}
	return state.ExitCode()
}

// windowsExecutable is runProcess's lookup on Windows: the first word becomes the full path of that
// program, so cmd.exe never runs one from the current directory.
func (d *Dispatcher) windowsExecutable(commandline string) string {
	match := windowsProgram.FindStringSubmatch(commandline)
	if match == nil {
		return commandline
	}
	name := match[1]
	if builtinCmd[strings.ToLower(name)] {
		return commandline
	}
	found, ok := findExecutable(name, d.Env, "")
	if !ok {
		found = name
	}
	return Escape(found) + commandline[len(name):]
}

var windowsProgram = regexp.MustCompile(`^([^:/\\]+) `)

var builtinCmd = map[string]bool{}

func init() {
	for _, name := range strings.Fields(`assoc break call cd chdir cls color copy date del dir echo endlocal erase exit
		for ftype goto help if label md mkdir mklink move path pause popd prompt pushd rd rem ren rename rmdir set
		setlocal shift start time title type ver vol`) {
		builtinCmd[name] = true
	}
}

// SignalCause is the cause Pico's run is canceled with when it receives a signal.
type SignalCause struct{ Signal os.Signal }

func (s SignalCause) Error() string { return "received " + s.Signal.String() }
