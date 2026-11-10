//go:build !windows

package cli

import (
	"context"
	"os/exec"
)

// editorCommand runs line through sh with its output on the terminal, as Composer's system() call does.
func editorCommand(ctx context.Context, line string) *exec.Cmd {
	return exec.CommandContext(ctx, "sh", "-c", line+" > `tty`") // #nosec G204 -- the user's own editor, as Composer runs it.
}
