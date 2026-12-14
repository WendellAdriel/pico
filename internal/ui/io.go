package ui

import (
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// Verbosity uses Symfony Console's levels, so SHELL_VERBOSITY and -v flags mean the same as in Composer.
type Verbosity int

const (
	Quiet       Verbosity = 16
	Normal      Verbosity = 32
	Verbose     Verbosity = 64
	VeryVerbose Verbosity = 128
	Debug       Verbosity = 256
)

// IO is where a command writes. Results go to Out, and messages for people go to Err, as in Composer.
type IO struct {
	In           io.Reader
	Out          io.Writer
	Err          io.Writer
	OutDecorated bool
	ErrDecorated bool
	Verbosity    Verbosity
	Interactive  bool
	// Terminal is true when In and Err are both terminals, so prompts and progress can redraw.
	Terminal bool
	// ASCII limits drawing to ASCII characters, for terminals without Unicode support.
	ASCII bool
	// Wording rewrites messages for people before they reach stderr, such as Pico's name for Composer's.
	Wording func(string) string
	// ErrTerminal is true when Err is a terminal, and Width is its width in columns, 0 when unknown.
	ErrTerminal bool
	Width       int
	// View draws dependency commands in Pico's design. Nil prints Composer's lines.
	View View
	// ProfileStart is set by --profile: Composer's lines then start with the memory in use and the time
	// since it, as ConsoleIO::enableDebugging does.
	ProfileStart time.Time

	// pending holds inline text for the View until its line ends.
	pending string

	// mu keeps whole messages together when parallel downloads write at once.
	mu sync.Mutex
	// statusShown means stderr ends in a status line that the next message must start below.
	statusShown bool
	// statusEncoders write the program status to the terminal, and programStatus is the last one written.
	statusEncoders []statusEncoder
	programStatus  *ProgramStatus
	// afterCard means stderr ends with a card and the blank line after it.
	afterCard bool
	// headerLast means the command's header is the last line printed, which a question keeps a blank
	// line under.
	headerLast bool
	// holding keeps warning cards in held until the command's header prints, and warned holds the
	// warnings already shown, so a repeated one shows once.
	holding bool
	// Global is set while pico global runs a command in COMPOSER_HOME, so cards suggest pico global commands.
	Global bool
	// headed is set once WriteHeader printed the command's header.
	headed bool
	// pendingHeader prints before the first output unless the command writes its own header first.
	pendingHeader string
	held          []Card
	warned        shownWarnings
}

// Scoped is card with its Try commands run where the current command runs: through pico global during a
// global run.
func (o *IO) Scoped(card Card) Card {
	if !o.Global || len(card.Try) == 0 {
		return card
	}
	try := make([]string, len(card.Try))
	for i, step := range card.Try {
		switch {
		case strings.HasPrefix(step, "pico global "), strings.HasPrefix(step, "<pico-name>pico global "):
			try[i] = step
		case strings.HasPrefix(step, "pico "):
			try[i] = "pico global " + step[len("pico "):]
		case strings.HasPrefix(step, "<pico-name>pico "):
			try[i] = "<pico-name>pico global " + step[len("<pico-name>pico "):]
		default:
			try[i] = step
		}
	}
	card.Try = try
	return card
}

// Headed reports whether the run printed its header, so a view leaves its own out.
func (o *IO) Headed() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.headed
}

// Write prints a message line to stdout at normal verbosity.
func (o *IO) Write(message string) {
	o.WriteAt(Normal, message)
}

// WriteError prints a message line to stderr at normal verbosity.
func (o *IO) WriteError(message string) {
	o.WriteErrorAt(Normal, message)
}

// WriteAt prints a message line to stdout at verbosity v, sanitized as ConsoleIO's write is.
func (o *IO) WriteAt(v Verbosity, message string) {
	message = Sanitize(message)
	if o.View != nil && o.OutDecorated {
		if v <= o.Verbosity {
			o.View.Message(v, message)
		}
		return
	}
	if v <= o.Verbosity {
		o.mu.Lock()
		defer o.mu.Unlock()
		o.endStatus()
		o.releaseHeld()
		o.afterCard, o.headerLast = false, false
		write(o.Out, Format(o.profiled(message), o.OutDecorated)+"\n")
	}
}

// WriteErrorAt prints a message line to stderr at verbosity v, sanitized as ConsoleIO's writeError is.
func (o *IO) WriteErrorAt(v Verbosity, message string) {
	message = Sanitize(message)
	if o.View != nil {
		if v > o.Verbosity {
			return
		}
		o.mu.Lock()
		// A line started inline is Composer's narration of a package operation the view already draws,
		// such as "  - Installing acme/lib (1.0.0): Cloning 1a2b3c", so the view shows it as a detail.
		if o.pending != "" {
			message, o.pending, v = o.pending+message, "", max(v, Verbose)
		}
		o.mu.Unlock()
		if v <= o.Verbosity {
			o.View.Message(v, message)
		}
		return
	}
	if v > o.Verbosity {
		return
	}
	message = o.reworded(message)
	if card, ok := taggedCard(message); ok && o.DrawsCards() && v < Verbose {
		o.writeCard(card)
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.endStatus()
	o.releaseHeld()
	o.afterCard, o.headerLast = false, false
	write(o.Err, Format(o.profiled(message), o.ErrDecorated)+"\n")
}

// profiled starts message with Composer's [memory/time] prefix while --profile is on.
func (o *IO) profiled(message string) string {
	if o.ProfileStart.IsZero() {
		return message
	}
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	return fmt.Sprintf("[%.1fMiB/%.2fs] %s", float64(memory.HeapAlloc)/1024/1024, time.Since(o.ProfileStart).Seconds(), message)
}

// WriteBlock prints rendered lines to stdout with a blank line before and after them, as cards are spaced:
// the blank before is left out when a card's blank line already ends the output.
func (o *IO) WriteBlock(text string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.endStatus()
	o.releaseHeld()
	lead := "\n"
	if o.afterCard {
		lead = ""
	}
	o.afterCard, o.headerLast = true, false
	write(o.Out, lead+text+"\n\n")
}

// WriteErrorInline prints to stderr at normal verbosity without ending the line.
func (o *IO) WriteErrorInline(message string) {
	message = Sanitize(message)
	if o.View != nil {
		o.mu.Lock()
		o.pending += message
		o.mu.Unlock()
		return
	}
	if Normal <= o.Verbosity {
		o.mu.Lock()
		defer o.mu.Unlock()
		o.endStatus()
		o.releaseHeld()
		o.afterCard, o.headerLast = false, false
		write(o.Err, Format(o.profiled(o.reworded(message)), o.ErrDecorated))
	}
}

// StatusErrorAt shows a status line on stderr that the next status line replaces in place, where
// Composer calls overwriteError. Piped, without colors, or when the line would wrap, each status
// prints its own line instead.
func (o *IO) StatusErrorAt(v Verbosity, message string) {
	message = Sanitize(message)
	if v > o.Verbosity {
		return
	}
	if o.View != nil {
		o.View.Message(v, message)
		return
	}
	text := Format(o.reworded(message), o.ErrDecorated)
	if !o.ErrTerminal || !o.ErrDecorated || o.Width <= 0 || ansi.StringWidth(text) >= o.Width {
		o.WriteErrorAt(v, message)
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.releaseHeld()
	write(o.Err, "\r"+text+"\x1b[K")
	o.statusShown = true
}

// endStatus moves below a status line, so the next message starts on its own line.
func (o *IO) endStatus() {
	if o.statusShown {
		o.statusShown = false
		write(o.Err, "\n")
	}
}

func (o *IO) reworded(message string) string {
	if o.Wording == nil {
		return message
	}
	return o.Wording(message)
}

// WriteRaw prints data to stdout unchanged, for machine formats such as JSON and XML.
func (o *IO) WriteRaw(data string) {
	if o.Verbosity > Quiet {
		o.mu.Lock()
		defer o.mu.Unlock()
		o.releaseHeld()
		// A card already ends with a blank line, so drawn output that starts with one keeps a single gap.
		if o.afterCard {
			data = strings.TrimPrefix(data, "\n")
		}
		o.afterCard, o.headerLast = false, false
		write(o.Out, data)
	}
}

// WriteErrorRaw prints data to stderr unchanged, as a child process's error output.
func (o *IO) WriteErrorRaw(data string) {
	if o.Verbosity > Quiet {
		o.mu.Lock()
		defer o.mu.Unlock()
		o.endStatus()
		o.releaseHeld()
		write(o.Err, data)
	}
}

// Decorated reports whether stdout shows colors.
func (o *IO) Decorated() bool {
	return o.OutDecorated
}

// write ignores errors, as Symfony's output does: a closed pipe must not turn a finished command into a failure.
func write(w io.Writer, text string) {
	_, _ = io.WriteString(w, text)
}

// ColorSupported follows Symfony's StreamOutput::hasColorSupport for a stream that is (or is not) a terminal.
func ColorSupported(terminal bool, getenv func(string) (string, bool)) bool {
	if noColor, _ := getenv("NO_COLOR"); noColor != "" {
		return false
	}
	msystem, _ := getenv("MSYSTEM")
	if !terminal && strings.ToUpper(msystem) != "MINGW32" && strings.ToUpper(msystem) != "MINGW64" {
		return false
	}
	if program, _ := getenv("TERM_PROGRAM"); program == "Hyper" {
		return true
	}
	for _, name := range []string{"COLORTERM", "ANSICON"} {
		if _, ok := getenv(name); ok {
			return true
		}
	}
	if conEmu, _ := getenv("ConEmuANSI"); conEmu == "ON" {
		return true
	}
	term, _ := getenv("TERM")
	if term == "dumb" {
		return false
	}
	return colorTerm(term)
}

func colorTerm(term string) bool {
	for _, prefix := range []string{"screen", "xterm", "vt100", "vt220", "putty", "rxvt", "ansi", "cygwin", "linux"} {
		if strings.HasPrefix(term, prefix) {
			return true
		}
	}
	return strings.HasSuffix(term, "-256") || strings.HasSuffix(term, "-256color") ||
		strings.HasSuffix(term, "-256-bce") || strings.HasSuffix(term, "-256color-bce")
}
