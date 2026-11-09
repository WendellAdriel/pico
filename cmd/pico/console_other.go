//go:build !windows

package main

import "os"

// enableVirtualTerminal reports Windows virtual terminal support, which other systems do not need.
func enableVirtualTerminal(*os.File) bool {
	return false
}
