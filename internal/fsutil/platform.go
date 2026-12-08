package fsutil

import (
	"bytes"
	"os"
	"strings"
	"sync"
)

// IsWindowsSubsystemForLinux is Platform::isWindowsSubsystemForLinux: Linux whose /proc/version names
// Microsoft, outside a container.
var IsWindowsSubsystemForLinux = sync.OnceValue(func() bool {
	version, err := os.ReadFile("/proc/version")
	return err == nil && bytes.Contains(bytes.ToLower(version), []byte("microsoft")) && !IsDocker()
})

// IsDocker is Platform::isDocker.
func IsDocker() bool {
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
