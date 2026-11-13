package fsutil

import "testing"

func TestVirtualBoxGuestMatchesComposer(t *testing.T) {
	for _, tc := range []struct {
		name  string
		probe vboxProbe
		lsmod string
		want  bool
	}{
		{"windows never", vboxProbe{goos: "windows", user: "vagrant", runtimeEnv: "virtualbox"}, "vboxguest", false},
		{"vagrant user", vboxProbe{goos: "darwin", user: "vagrant"}, "", true},
		{"runtime env", vboxProbe{goos: "darwin", runtimeEnv: "virtualbox"}, "", true},
		{"other runtime env", vboxProbe{goos: "linux", runtimeEnv: "VirtualBox"}, "", false},
		{"guest module on linux", vboxProbe{goos: "linux"}, "vboxguest 1 0", true},
		{"lsmod ignored elsewhere", vboxProbe{goos: "freebsd"}, "vboxguest", false},
		{"plain linux", vboxProbe{goos: "linux", user: "me"}, "ext4", false},
	} {
		lsmod := tc.lsmod
		tc.probe.runLsmod = func() (string, bool) { return lsmod, lsmod != "" }
		if got := tc.probe.guest(); got != tc.want {
			t.Errorf("%s: guest() = %v, want %v", tc.name, got, tc.want)
		}
	}
}
