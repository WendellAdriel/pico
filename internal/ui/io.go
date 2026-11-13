package ui

import (
	"io"
	"strings"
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
}

// Write prints a message line to stdout at normal verbosity.
func (o *IO) Write(message string) {
	o.WriteAt(Normal, message)
}

// WriteError prints a message line to stderr at normal verbosity.
func (o *IO) WriteError(message string) {
	o.WriteErrorAt(Normal, message)
}

func (o *IO) WriteAt(v Verbosity, message string) {
	if v <= o.Verbosity {
		write(o.Out, Format(message, o.OutDecorated)+"\n")
	}
}

func (o *IO) WriteErrorAt(v Verbosity, message string) {
	if v <= o.Verbosity {
		write(o.Err, Format(message, o.ErrDecorated)+"\n")
	}
}

// WriteErrorInline prints to stderr at normal verbosity without ending the line.
func (o *IO) WriteErrorInline(message string) {
	if Normal <= o.Verbosity {
		write(o.Err, Format(message, o.ErrDecorated))
	}
}

// WriteRaw prints data to stdout unchanged, for machine formats such as JSON and XML.
func (o *IO) WriteRaw(data string) {
	if o.Verbosity > Quiet {
		write(o.Out, data)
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
func ColorSupported(terminal bool, getenv func(string) (string, bool), windowsVT bool) bool {
	if noColor, _ := getenv("NO_COLOR"); noColor != "" {
		return false
	}
	msystem, _ := getenv("MSYSTEM")
	if !terminal && strings.ToUpper(msystem) != "MINGW32" && strings.ToUpper(msystem) != "MINGW64" {
		return false
	}
	if windowsVT {
		return true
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
