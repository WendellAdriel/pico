package archive

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"
)

// extractWithTool runs the command Composer runs for xz and rar archives, then holds the result to the
// same rules as a native extraction: limits, and no link out of the directory (checked by Extract).
func extractWithTool(ctx context.Context, r Request, t *tree, command []string) error {
	cmd := exec.CommandContext(ctx, command[0], command[1:]...) // #nosec G204 -- fixed tools, archive path as one argument.
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		output := stderr.String()
		if output == "" {
			output = err.Error()
		}
		return fmt.Errorf("Failed to execute %s\n\n%s", strings.Join(command, " "), output)
	}
	return filepath.WalkDir(r.Dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == r.Dir {
			return err
		}
		if err := t.count(); err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		t.bytes += info.Size()
		if t.bytes > t.limits.MaxBytes {
			return fmt.Errorf("%w: more than %d bytes", ErrLimit, t.limits.MaxBytes)
		}
		return nil
	})
}
