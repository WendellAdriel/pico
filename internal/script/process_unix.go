//go:build !windows

package script

import (
	"context"
	"os"
	"os/exec"
	"syscall"
)

// shellCommand runs commandline with /bin/sh -c, as proc_open does with a string command. Ctrl-C reaches
// the child itself and Pico waits for it, as Composer does, so the command has no context to cancel.
func shellCommand(commandline string, _ *[]string) *exec.Cmd {
	return exec.CommandContext(context.Background(), "/bin/sh", "-c", commandline) // #nosec G204 -- scripts are the project's own commands.
}

func terminate(process *os.Process) {
	_ = process.Signal(syscall.SIGTERM)
	_ = process.Kill()
}

// stop passes the signal Pico received on to the shell, or SIGTERM when it has none.
func stop(process *os.Process, sig os.Signal) {
	if sig == nil {
		sig = syscall.SIGTERM
	}
	_ = process.Signal(sig)
}
