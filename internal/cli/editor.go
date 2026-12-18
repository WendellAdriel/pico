package cli

import (
	"context"
	"os/exec"

	"github.com/WendellAdriel/pico/internal/script"
)

// findEditor is $EDITOR, escaped for the shell, or the first editor found on PATH, as Composer picks
// one. It is empty when there is none.
func findEditor(env *Env) string {
	if editor, ok := env.Getenv("EDITOR"); ok && editor != "" {
		return script.Escape(editor)
	}
	for _, candidate := range []string{"editor", "vim", "vi", "nano", "pico", "ed"} {
		if _, err := exec.LookPath(candidate); err == nil {
			return candidate
		}
	}
	return ""
}

// editorCommand runs line through sh with its output on the terminal, as Composer's system() call does.
func editorCommand(ctx context.Context, line string) *exec.Cmd {
	return exec.CommandContext(ctx, "sh", "-c", line+" > `tty`") // #nosec G204 -- the user's own editor, as Composer runs it.
}
