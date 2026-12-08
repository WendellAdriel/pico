package ui

import (
	"encoding/base64"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// ProgramState is a state of Composer's ProgramStatus, reported to the terminal while a command runs.
type ProgramState string

const (
	StateIdle    ProgramState = "idle"
	StateWorking ProgramState = "working"
	StateDone    ProgramState = "done"
	StateBlocked ProgramState = "blocked"
	StateError   ProgramState = "error"
)

// Kinds of blocked state, as OSC 7501 names the reason a program waits for the person.
const (
	KindPermission = "permission"
	KindQuestion   = "question"
	KindAuth       = "auth"
)

// ProgramStatus is what the terminal is told about the program, as Composer's ProgramStatus.
type ProgramStatus struct {
	State   ProgramState
	Message string
	// Kind says why a blocked program waits; other states ignore it.
	Kind string
}

// StatusFromExitCode is ProgramStatus::fromExitCode: shell codes for SIGHUP, SIGINT and SIGTERM mean cancellation.
func StatusFromExitCode(code int) ProgramStatus {
	switch code {
	case 129, 130, 143:
		return ProgramStatus{State: StateIdle}
	case 0:
		return ProgramStatus{State: StateDone}
	}
	return ProgramStatus{State: StateError}
}

// statusEncoder writes a ProgramStatus as one OSC command.
type statusEncoder interface {
	command() string
	// start is the payload sent when a command starts, or "" for none.
	start() string
	encode(ProgramStatus) string
}

// osc7501 encodes Composer's Osc7501ProgramStatusEncoder root records.
type osc7501 struct{}

func (osc7501) command() string { return "7501" }

func (e osc7501) start() string { return e.encode(ProgramStatus{State: StateWorking}) }

func (osc7501) encode(s ProgramStatus) string {
	payload := "state=" + string(s.State) + ":app=composer"
	if s.State == StateBlocked && slices.Contains([]string{KindPermission, KindQuestion, KindAuth}, s.Kind) {
		payload += ":kind=" + s.Kind
	}
	if s.Message != "" {
		payload += ":msg=" + base64.StdEncoding.EncodeToString([]byte(statusMessage(s.Message, 2048)))
	}
	return payload
}

// osc9 encodes Composer's Osc9ProgressEncoder, the ConEmu progress report. Pico reports no percentages.
type osc9 struct{}

func (osc9) command() string { return "9;4" }

// start sends nothing: prompts activate the indicator instead of every command starting a spinner.
func (osc9) start() string { return "" }

func (osc9) encode(s ProgramStatus) string {
	switch s.State {
	case StateWorking:
		return "3"
	case StateBlocked:
		return "4"
	case StateError:
		return "2"
	}
	return "0"
}

// StatusEncoders follows TerminalStatusPolicy: COMPOSER_TERMINAL_STATUS picks the protocols, and "auto"
// adds OSC 9;4 only in terminals known to support it.
func StatusEncoders(getenv func(string) (string, bool)) []statusEncoder {
	value := func(name string) string {
		v, _ := getenv(name)
		return v
	}
	var protocols []string
	switch setting := strings.TrimSpace(value("COMPOSER_TERMINAL_STATUS")); setting {
	case "", "auto":
		protocols = []string{"7501"}
		if supportsProgress(value) {
			protocols = append(protocols, "9;4")
		}
	case "off":
	default:
		// Unknown values are ignored, so values such as "0" or "false" turn reporting off.
		for p := range strings.SplitSeq(setting, ",") {
			if p = strings.TrimSpace(p); (p == "7501" || p == "9;4") && !slices.Contains(protocols, p) {
				protocols = append(protocols, p)
			}
		}
	}
	// Rich status goes last so a progress report cannot overwrite it.
	var encoders []statusEncoder
	if slices.Contains(protocols, "9;4") {
		encoders = append(encoders, osc9{})
	}
	if slices.Contains(protocols, "7501") {
		encoders = append(encoders, osc7501{})
	}
	return encoders
}

var (
	multiplexerTerm = lazyregexp.New(`^(?:screen|tmux)(?:[-.]|$)`)
	releaseVersion  = lazyregexp.New(`^\d+\.\d+\.\d+$`)
)

func supportsProgress(value func(string) string) bool {
	// Outer terminal identity does not establish support through another terminal.
	for _, name := range []string{"TMUX", "STY", "SSH_TTY", "SSH_CONNECTION"} {
		if value(name) != "" {
			return false
		}
	}
	if multiplexerTerm.MatchString(value("TERM")) {
		return false
	}
	if value("WT_SESSION") != "" || value("ConEmuANSI") == "ON" {
		return true
	}
	minimum := map[string]string{"ghostty": "1.2.0", "iTerm.app": "3.6.6"}[value("TERM_PROGRAM")]
	version := value("TERM_PROGRAM_VERSION")
	return minimum != "" && releaseVersion.MatchString(version) && !olderRelease(version, minimum)
}

// olderRelease compares two x.y.z versions as version_compare does for plain numbers.
func olderRelease(version, minimum string) bool {
	a, b := strings.Split(version, "."), strings.Split(minimum, ".")
	for i := range a {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x < y
		}
	}
	return false
}

// escapeSequence matches what ConsoleIO::sanitize removes from a message without newlines.
var escapeSequence = lazyregexp.New("\x1b\\[[\x30-\x3f]*[\x20-\x2f]*[\x40-\x7e]|\x1b\\].*?(?:\x1b\\\\|\x07)|\x1b.|[\x01-\x1a]")

// statusMessage cleans a message as AbstractOscProgramStatusEncoder::sanitizeMessage does: invalid UTF-8
// becomes "?", escape sequences, control characters and formatting tags go, and the result is cut to
// maxBytes without splitting a character.
func statusMessage(message string, maxBytes int) string {
	var valid strings.Builder
	for i := 0; i < len(message); {
		r, size := utf8.DecodeRuneInString(message[i:])
		if r == utf8.RuneError && size == 1 {
			valid.WriteByte('?')
		} else {
			valid.WriteString(message[i : i+size])
		}
		i += size
	}
	message = escapeSequence.ReplaceAllString(valid.String(), "")
	message = strings.Map(func(r rune) rune {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return -1
		}
		return r
	}, message)
	message = Format(message, false)
	if len(message) > maxBytes {
		message = message[:maxBytes]
		for !utf8.ValidString(message) {
			message = message[:len(message)-1]
		}
	}
	return strings.Trim(message, phpjson.TrimSet)
}

// EnableProgramStatus chooses the terminal status protocols from the environment. Status is only
// written to a decorated, non-quiet stderr that is a terminal, as Composer's OscHelper requires.
func (o *IO) EnableProgramStatus(getenv func(string) (string, bool)) bool {
	o.statusEncoders = StatusEncoders(getenv)
	return o.programStatusEnabled()
}

func (o *IO) programStatusEnabled() bool {
	return len(o.statusEncoders) > 0 && o.ErrDecorated && o.ErrTerminal && o.Verbosity > Quiet
}

// StartProgramStatus reports that the command is working.
func (o *IO) StartProgramStatus() {
	if !o.programStatusEnabled() {
		return
	}
	o.programStatus = &ProgramStatus{State: StateWorking}
	for _, e := range o.statusEncoders {
		if payload := e.start(); payload != "" {
			o.writeOSC(e.command(), payload)
		}
	}
}

// WriteProgramStatus reports s to the terminal when status reporting is on.
func (o *IO) WriteProgramStatus(s ProgramStatus) {
	if !o.programStatusEnabled() {
		return
	}
	o.programStatus = &s
	for _, e := range o.statusEncoders {
		o.writeOSC(e.command(), e.encode(s))
	}
}

// blockedOn reports a prompt as Composer's askQuestion does, and returns the call that restores the
// status from before it.
func (o *IO) blockedOn(question, kind string) func() {
	if !o.programStatusEnabled() {
		return func() {}
	}
	previous := ProgramStatus{State: StateWorking}
	if o.programStatus != nil {
		previous = *o.programStatus
	}
	o.WriteProgramStatus(ProgramStatus{State: StateBlocked, Message: question, Kind: kind})
	return func() { o.WriteProgramStatus(previous) }
}

func (o *IO) writeOSC(command, payload string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	write(o.Err, "\x1b]"+command+";"+payload+"\x1b\\")
}
