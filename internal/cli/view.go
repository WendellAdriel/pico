package cli

import "github.com/WendellAdriel/pico/internal/ui"

// drawn runs a dependency command with Pico's terminal design when stderr is a decorated terminal
// (decision 0014). Piped, uncolored, quiet and -vvv runs keep Composer's lines.
func drawn(name string, run func(*Context) error) func(*Context) error {
	return func(c *Context) error {
		io := c.IO
		if !io.ErrDecorated || io.Verbosity <= ui.Quiet || io.Verbosity >= ui.Debug {
			return run(c)
		}
		view := ui.NewCommandView(io, name)
		if io.Terminal && !(noProgress(c)) {
			view.StartLive(c.Ctx)
		}
		io.View = view
		err := run(c)
		view.Close(err != nil)
		io.View = nil
		return err
	}
}

// noProgress reports --no-progress on the commands that define it.
func noProgress(c *Context) bool {
	_, defined := c.Command.Definition.option("no-progress")
	return defined && c.Input.OptionBool("no-progress")
}

// drawsReports tells a report command, such as validate, to print Pico's layout: stdout shows colors
// and the run is neither quiet nor -vvv. Otherwise it prints Composer's lines.
func drawsReports(io *ui.IO) bool {
	return io.OutDecorated && io.Verbosity > ui.Quiet && io.Verbosity < ui.Debug
}
