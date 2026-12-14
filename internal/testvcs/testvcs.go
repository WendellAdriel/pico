// Package testvcs holds what tests of the svn, hg, fossil and perforce support share.
package testvcs

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// Require skips the test when one of the programs is not on PATH, or fails it when
// PICO_REQUIRE_VCS_TOOLS=1, as CI sets so a missing tool cannot hide a failure.
func Require(t testing.TB, programs ...string) {
	t.Helper()
	for _, program := range programs {
		if _, err := exec.LookPath(program); err == nil {
			continue
		}
		if os.Getenv("PICO_REQUIRE_VCS_TOOLS") == "1" {
			t.Fatalf("%s is not installed, and PICO_REQUIRE_VCS_TOOLS=1 requires it", program)
		}
		t.Skipf("%s is not installed; set PICO_REQUIRE_VCS_TOOLS=1 to fail instead", program)
	}
}

// StartP4d runs a Perforce server in root on a free local port until the test ends, and returns the
// port. Composer accepts only [tcp|ssl:][host:]port ports, so an rsh: server cannot stand in. -C0 keeps
// the server case-sensitive on macOS too, as it is on Linux.
func StartP4d(t testing.TB, root string, environ []string) string {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := "127.0.0.1:" + strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	_ = listener.Close()
	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(context.Background(), "p4d", "-C0", "-r", root, "-p", port, "-L", filepath.Join(root, "log"), "-q") // #nosec G204 -- the test's own server.
	cmd.Env = environ
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	for range 100 {
		if conn, err := (&net.Dialer{}).DialContext(context.Background(), "tcp", port); err == nil {
			_ = conn.Close()
			return port
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("p4d did not start on %s", port)
	return ""
}
