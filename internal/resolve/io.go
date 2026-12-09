package resolve

import "github.com/WendellAdriel/pico/internal/ui"

// IO receives the resolver's messages on stdout (WriteAt) and stderr (WriteErrorAt). A nil IO drops them.
type IO interface {
	WriteAt(v ui.Verbosity, message string)
	WriteErrorAt(v ui.Verbosity, message string)
}

// emit reports an event to an IO that draws events, or prints its Composer line.
func emit(io IO, e ui.Event) {
	if emitter, ok := io.(interface{ Emit(e ui.Event) }); ok {
		emitter.Emit(e)
		return
	}
	if e.Verbosity == 0 {
		e.Verbosity = ui.Normal
	}
	writeError(io, e.Verbosity, e.Text)
	if e.Detail != "" {
		writeError(io, ui.Normal, e.Detail)
	}
}

func writeError(io IO, v ui.Verbosity, message string) {
	if io != nil {
		io.WriteErrorAt(v, message)
	}
}
