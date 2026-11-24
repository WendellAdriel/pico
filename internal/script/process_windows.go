//go:build windows

package script

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// shellCommand runs commandline through cmd.exe as Symfony Process does on Windows. Quoted parts that
// cmd.exe would expand move into variables added to env.
func shellCommand(commandline string, env *[]string) *exec.Cmd {
	comSpec := comSpecPath(*env)
	cmd := exec.CommandContext(context.Background(), comSpec) // #nosec G204 -- scripts are the project's own commands.
	line := `"` + backslashesBeforeQuote.ReplaceAllString(comSpec, `$1$1\"`) + `" /V:ON /E:ON /D /C (` + strings.ReplaceAll(prepareWindowsCommandLine(commandline, env), "\n", " ") + ")"
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line}
	return cmd
}

func comSpecPath(env []string) string {
	e := &Environment{vars: env, windows: true}
	if found, ok := findExecutable("cmd.exe", e, ""); ok {
		return found
	}
	root := e.Get("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	return root + `\System32\cmd.exe`
}

func terminate(process *os.Process) {
	_ = process.Kill()
}

// stop ends the process: Windows cannot pass a signal on.
func stop(process *os.Process, _ os.Signal) {
	_ = process.Kill()
}
