package cli

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/ui"
)

// drawn runs a dependency command with Pico's terminal design when stderr is a decorated terminal
// (decision 0014). Piped, uncolored, quiet and -vvv runs keep Composer's lines.
func drawn(name string, run func(*Context) error) func(*Context) error {
	return func(c *Context) error {
		io := c.IO
		if !io.ErrDecorated || io.Verbosity <= ui.Quiet || io.Verbosity >= ui.Debug {
			return run(c)
		}
		view := ui.NewCommandView(io, name)
		view.Detail = viewDetail(c, name)
		if io.Terminal && !(noProgress(c)) {
			view.StartLive(c.Ctx)
		}
		io.View = view
		err := run(c)
		view.Close(err != nil)
		io.View = nil
		writeWorkspaceResult(c, view.Summary())
		return err
	}
}

// viewDetail is what a drawn command's header names after it: the packages it was given, or the files
// install and update read and write.
func viewDetail(c *Context, name string) string {
	if packages, ok := c.Input.Argument("packages").([]string); ok && len(packages) > 0 {
		return strings.Join(packages, " ")
	}
	switch name {
	case "patch":
		return c.Input.Argument("package").(string)
	case "patch-commit":
		return strings.TrimPrefix(filepath.ToSlash(c.Input.Argument("path").(string)), "vendor/.pico/patch/")
	case "install":
		if offlineInstall(c) {
			return ui.LockName() + "  offline"
		}
		return ui.LockName()
	case "update":
		return ui.ManifestName() + " → " + ui.LockName()
	}
	return ""
}

// noProgress reports --no-progress on the commands that define it.
func noProgress(c *Context) bool {
	_, defined := c.Command.Definition.option("no-progress")
	return defined && c.Input.OptionBool("no-progress")
}

// drawsReports tells a report command, such as validate, to print Pico's layout: stdout shows colors
// and the run is neither quiet nor -vvv. Otherwise it prints Composer's lines.
func drawsReports(io *ui.IO) bool {
	return io.DrawsReports()
}

// checkMark is the success mark, "ok" on a terminal that only shows ASCII.
func checkMark(io *ui.IO) string {
	if io.ASCII {
		return "ok"
	}
	return "✓"
}

// failMark is the failure mark, "x" on a terminal that only shows ASCII.
func failMark(io *ui.IO) string {
	if io.ASCII {
		return "x"
	}
	return "✗"
}

// composerTagged is text in one of Composer's styles.
func composerTagged(style, text string) string {
	return "<" + style + ">" + text + "</" + style + ">"
}

// arrow points from one version to the next, "->" on a terminal that only shows ASCII.
func arrow(io *ui.IO) string {
	if io.ASCII {
		return "->"
	}
	return "→"
}

// workspaceResultEnv names the file pico workspace reads a member run's summary from, for its row.
const workspaceResultEnv = "PICO_WORKSPACE_RESULT"

// writeWorkspaceResult saves the summary line for pico workspace when it started this run.
func writeWorkspaceResult(c *Context, summary string) {
	if path, ok := c.Env.Getenv(workspaceResultEnv); ok && path != "" && summary != "" {
		_ = os.WriteFile(path, []byte(summary), 0o600) // #nosec G703 -- a file the parent pico workspace created.
	}
}
