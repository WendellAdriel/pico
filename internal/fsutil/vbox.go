package fsutil

import (
	"context"
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"strings"
	"sync"
	"time"
)

// vboxProbe holds what Platform::isVirtualBoxGuest looks at.
type vboxProbe struct {
	goos, user, runtimeEnv string
	runLsmod               func() (string, bool)
}

func (p vboxProbe) guest() bool {
	if p.goos == "windows" {
		return false
	}
	if p.user == "vagrant" || p.runtimeEnv == "virtualbox" {
		return true
	}
	if p.goos != "linux" {
		return false
	}
	out, ok := p.runLsmod()
	return ok && strings.Contains(out, "vboxguest")
}

var virtualBoxGuest = sync.OnceValue(func() bool {
	probe := vboxProbe{goos: runtime.GOOS, runtimeEnv: os.Getenv("COMPOSER_RUNTIME_ENV")}
	if u, err := user.Current(); err == nil {
		probe.user = u.Username
	}
	probe.runLsmod = func() (string, bool) {
		// lsmod prints /proc/modules; reading it directly saves starting a process.
		if out, err := os.ReadFile("/proc/modules"); err == nil {
			return string(out), true
		}
		out, err := exec.CommandContext(context.Background(), "lsmod").Output()
		return string(out), err == nil
	}
	return probe.guest()
})

// WorkaroundFilesystemIssues is Platform::workaroundFilesystemIssues: a VirtualBox guest, found as
// Composer finds it, waits 200 ms after file operations so shared folders catch up.
func WorkaroundFilesystemIssues() {
	if virtualBoxGuest() {
		time.Sleep(200 * time.Millisecond)
	}
}
