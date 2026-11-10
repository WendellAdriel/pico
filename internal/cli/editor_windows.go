package cli

import (
	"context"
	"os/exec"
	"syscall"
)

// editorCommand runs line through cmd.exe as PHP's system() does. The command line is set whole, because
// Go's argument quoting escapes quotes in a way cmd.exe does not read.
func editorCommand(ctx context.Context, line string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "cmd") // #nosec G204 -- the user's own editor, as Composer runs it.
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /s /c "` + line + `"`}
	return cmd
}
