package cli

import (
	"context"
	"os"

	"github.com/WendellAdriel/pico/internal/banner"
	"github.com/WendellAdriel/pico/internal/ui"
)

// drawBanner draws Pico's banner on init, create-project, about and --version, and reports whether it did.
// It shows only to a person at a color terminal: stdout and stderr are terminals with colors, output is
// not quiet or limited to ASCII, and NO_COLOR is unset, whatever --ansi says. It animates only when the
// command may ask questions; without that it draws its last frame at once.
func drawBanner(ctx context.Context, out *ui.IO, env *Env, width int, version string, animate bool) bool {
	if noColor, set := env.Getenv("NO_COLOR"); set && noColor != "" {
		return false
	}
	if !env.StdoutTerminal || !env.StderrTerminal || !out.OutDecorated || !out.ErrDecorated || out.ASCII || out.Verbosity < ui.Normal {
		return false
	}
	var in *os.File
	if f, ok := env.Stdin.(*os.File); ok && env.StdinTerminal {
		in = f
	}
	getenv := func(name string) string {
		value, _ := env.Getenv(name)
		return value
	}
	return banner.Show(ctx, banner.Options{In: in, Out: env.Stdout, Width: width, Version: version, Animate: animate && out.Interactive, Getenv: getenv})
}

// commandBanner draws the animated banner on init, create-project and about. With --no-interaction they
// show none, since nobody is there to watch it or skip it.
func commandBanner(c *Context) bool {
	return c.IO.Interactive && drawBanner(c.Ctx, c.IO, c.Env, c.App.width, c.App.version, true)
}
