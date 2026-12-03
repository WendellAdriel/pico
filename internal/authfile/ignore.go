package authfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
)

// Ignore adds the file name, such as pico.auth.yaml, to dir's .gitignore, creating the file when it is
// missing, and reports whether it changed the file.
func Ignore(dir, name string) (bool, error) {
	path := filepath.Join(dir, ".gitignore")
	data, err := os.ReadFile(path) // #nosec G304 -- the project's .gitignore.
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	for line := range strings.Lines(string(data)) {
		if strings.TrimPrefix(strings.TrimSpace(line), "/") == name {
			return false, nil
		}
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		data = append(data, '\n')
	}
	return true, fsutil.SafeFilePutContents(path, append(data, "/"+name+"\n"...), 0o666)
}
