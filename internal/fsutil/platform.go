package fsutil

import (
	"bytes"
	"os"
	"runtime"
	"strings"
	"sync"
)

// IsWindowsSubsystemForLinux is Platform::isWindowsSubsystemForLinux: Linux whose /proc/version names
// Microsoft, outside a container.
var IsWindowsSubsystemForLinux = sync.OnceValue(func() bool {
	if runtime.GOOS == "windows" {
		return false
	}
	version, err := os.ReadFile("/proc/version")
	return err == nil && bytes.Contains(bytes.ToLower(version), []byte("microsoft")) && !isDocker()
})

// isDocker is Platform::isDocker.
func isDocker() bool {
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv", "/var/run/.containerenv"} {
		if Exists(marker) {
			return true
		}
	}
	for _, cgroup := range []string{"/proc/self/mountinfo", "/proc/1/cgroup"} {
		data, err := os.ReadFile(cgroup) // #nosec G304 -- fixed kernel files.
		if err != nil {
			continue
		}
		if strings.Contains(string(data), "/var/lib/docker/") || strings.Contains(string(data), "/io.containerd.snapshotter") {
			return true
		}
	}
	return false
}
