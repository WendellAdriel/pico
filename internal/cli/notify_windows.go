package cli

import "syscall"

// detachedProcessFlag is DETACHED_PROCESS: the notifying process gets no console.
const detachedProcessFlag = 0x00000008

// detachedProcess starts the notifying process without a console and in its own process group, so
// Ctrl+C and closing the console leave it running.
func detachedProcess() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | detachedProcessFlag}
}
