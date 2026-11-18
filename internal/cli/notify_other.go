//go:build !windows

package cli

import "syscall"

// detachedProcess starts the notifying process in its own session, so the terminal's signals and closing
// leave it running.
func detachedProcess() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }
