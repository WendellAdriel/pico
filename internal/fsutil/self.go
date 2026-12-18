package fsutil

import (
	"os"
	"path/filepath"
	"sync"
)

// selfPath is the running executable with symlinks resolved, "" when it cannot be found.
var selfPath = sync.OnceValue(func() string {
	self, err := os.Executable()
	if err != nil {
		return ""
	}
	real, err := filepath.EvalSymlinks(self)
	if err != nil {
		return ""
	}
	return real
})

// IsSelf reports whether path runs this program, such as the php shim, a link to Pico.
func IsSelf(path string) bool {
	real, err := filepath.EvalSymlinks(path)
	return err == nil && real != "" && real == selfPath()
}
