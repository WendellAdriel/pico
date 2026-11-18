//go:build !windows

package parity

import (
	"syscall"
	"testing"
)

// withUmask022 sets the umask both tools see, since Pico writes package files as 0644 whatever the
// umask (decision 0010) while Composer's zip extraction applies it.
func withUmask022(t *testing.T) {
	previous := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(previous) })
}
