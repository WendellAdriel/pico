package php

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func startHost(t *testing.T, handlers map[string]Handler) (*Bridge, *safeBuffer, *safeBuffer) {
	t.Helper()
	return startHostWith(t, t.TempDir(), handlers)
}

func startHostWith(t *testing.T, dir string, handlers map[string]Handler) (*Bridge, *safeBuffer, *safeBuffer) {
	t.Helper()
	php := testPHP(t)
	script, err := filepath.Abs(filepath.Join("..", "..", "bridge", "host.php"))
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr safeBuffer
	b, err := Start(context.Background(), Options{
		PHP:      php,
		Script:   script,
		Dir:      dir,
		Stdout:   &stdout,
		Stderr:   &stderr,
		Handlers: handlers,
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	t.Cleanup(func() { _ = b.Close() })
	return b, &stdout, &stderr
}

func TestHostGetsIniSettingsAndRestoresXdebugMode(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "bridge", "host.php"))
	if err != nil {
		t.Fatal(err)
	}
	var stderr safeBuffer
	b, err := Start(context.Background(), Options{
		PHP: testPHP(t), Script: script, Dir: t.TempDir(), Stderr: &stderr, Ini: []string{"precision=9"},
		Env: []string{"XDEBUG_MODE=off", "PICO_XDEBUG_MODE=debug"},
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	t.Cleanup(func() { _ = b.Close() })
	var got map[string]any
	if err := b.Call(context.Background(), "test.settings", map[string]any{"ini": "precision", "env": "XDEBUG_MODE"}, &got); err != nil {
		t.Fatal(err)
	}
	if got["ini"] != "9" || got["env"] != "debug" || got["carried"] != false {
		t.Fatalf("got %v, want precision 9, XDEBUG_MODE debug and no PICO_XDEBUG_MODE", got)
	}
}

// The host sets memory_limit as bin/composer does: COMPOSER_MEMORY_LIMIT, or at least 1536M.
func TestHostSetsComposersMemoryLimit(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "bridge", "host.php"))
	if err != nil {
		t.Fatal(err)
	}
	var environ []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "COMPOSER_MEMORY_LIMIT=") {
			environ = append(environ, kv)
		}
	}
	for _, tc := range []struct{ ini, env, disabled, want string }{
		{ini: "123M", want: "1536M"},
		{ini: "2G", want: "2G"},
		{ini: "-1", want: "-1"},
		{ini: "-1", env: "256M", want: "256M"},
		{ini: "123M", env: "0", want: "1536M"},
		// bin/composer leaves the limit alone when ini_set is disabled, and the host still starts.
		{ini: "123M", env: "256M", disabled: "ini_set", want: "123M"},
	} {
		var stderr safeBuffer
		var env []string
		if tc.env != "" {
			env = []string{"COMPOSER_MEMORY_LIMIT=" + tc.env}
		}
		b, err := Start(context.Background(), Options{
			PHP: testPHP(t), Script: script, Dir: t.TempDir(), Stderr: &stderr,
			Ini: []string{"memory_limit=" + tc.ini, "disable_functions=" + tc.disabled}, Environ: environ, Env: env,
		})
		if err != nil {
			t.Fatalf("%v\n%s", err, stderr.String())
		}
		var got map[string]any
		err = b.Call(context.Background(), "test.settings", map[string]any{"ini": "memory_limit", "env": "COMPOSER_MEMORY_LIMIT"}, &got)
		_ = b.Close()
		if err != nil {
			t.Fatal(err)
		}
		if got["ini"] != tc.want {
			t.Errorf("memory_limit %s with COMPOSER_MEMORY_LIMIT %q: got %v, want %s", tc.ini, tc.env, got["ini"], tc.want)
		}
	}
}

func TestCallReturnsTheHostResult(t *testing.T) {
	b, _, _ := startHost(t, nil)
	var got map[string]any
	if err := b.Call(context.Background(), "test.echo", map[string]any{"name": "acme/lib", "n": 3}, &got); err != nil {
		t.Fatal(err)
	}
	if got["name"] != "acme/lib" || got["n"] != float64(3) {
		t.Fatalf("got %v", got)
	}
}

// The host calls back into Go while answering, and Go calls the host again from that callback.
func TestNestedCallbacksInBothDirections(t *testing.T) {
	var b *Bridge
	handlers := map[string]Handler{
		"go.installPath": func(ctx context.Context, s *Session, params json.RawMessage) (any, error) {
			var p struct{ Name string }
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, err
			}
			var vendor string
			if err := s.Call(ctx, "test.vendorDir", nil, &vendor); err != nil {
				return nil, err
			}
			return vendor + "/" + p.Name, nil
		},
	}
	b, _, _ = startHost(t, handlers)
	var path string
	if err := b.Call(context.Background(), "test.askGo", map[string]any{"method": "go.installPath", "params": map[string]any{"name": "acme/lib"}}, &path); err != nil {
		t.Fatal(err)
	}
	if path != "vendor/acme/lib" {
		t.Fatalf("got %q", path)
	}
}

func TestHostExceptionBecomesAnError(t *testing.T) {
	b, _, _ := startHost(t, nil)
	err := b.Call(context.Background(), "test.fail", map[string]any{"message": "plugin broke"}, nil)
	var remote *RemoteError
	if !errors.As(err, &remote) || remote.Message != "plugin broke" || remote.Class != "RuntimeException" {
		t.Fatalf("got %v", err)
	}
	// The session stays usable after a failed call.
	if err := b.Call(context.Background(), "test.echo", "still alive", nil); err != nil {
		t.Fatal(err)
	}
}

func TestGoHandlerErrorReachesTheHostAsAnException(t *testing.T) {
	handlers := map[string]Handler{
		"go.refuse": func(context.Context, *Session, json.RawMessage) (any, error) {
			return nil, errors.New("not allowed")
		},
	}
	b, _, _ := startHost(t, handlers)
	var caught string
	if err := b.Call(context.Background(), "test.askGoCatching", map[string]any{"method": "go.refuse"}, &caught); err != nil {
		t.Fatal(err)
	}
	if caught != "not allowed" {
		t.Fatalf("host caught %q", caught)
	}
}

// PHP's socket reads give up after default_socket_timeout, 60 seconds unless php.ini changes it, and a script or
// a download may keep Go from calling the host for longer.
func TestHostOutlivesTheSocketTimeout(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "bridge", "host.php"))
	if err != nil {
		t.Fatal(err)
	}
	var stderr safeBuffer
	b, err := Start(context.Background(), Options{
		PHP: testPHP(t), Script: script, Dir: t.TempDir(), Stderr: &stderr, Ini: []string{"default_socket_timeout=1"},
		Handlers: map[string]Handler{"slow": func(context.Context, *Session, json.RawMessage) (any, error) {
			time.Sleep(1500 * time.Millisecond)
			return "done", nil
		}},
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	t.Cleanup(func() { _ = b.Close() })
	time.Sleep(1500 * time.Millisecond)
	var got string
	if err := b.Call(context.Background(), "test.askGo", map[string]any{"method": "slow"}, &got); err != nil || got != "done" {
		t.Fatalf("got %q, %v\n%s", got, err, stderr.String())
	}
}

func TestHostDeathDuringACallFailsTheCall(t *testing.T) {
	b, _, _ := startHost(t, nil)
	done := make(chan error, 1)
	go func() { done <- b.Call(context.Background(), "test.exit", map[string]any{"code": 3}, nil) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "exit status 3") {
			t.Fatalf("got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("call hung after the host died")
	}
}

func TestCancellationStopsAHungHost(t *testing.T) {
	b, _, _ := startHost(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	started := time.Now()
	err := b.Call(ctx, "test.sleep", map[string]any{"seconds": 30}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
	if time.Since(started) > 5*time.Second {
		t.Fatal("cancellation took too long")
	}
}

// Plugin output on stdout and stderr, including from child processes, goes to the user and never into the protocol.
func TestPluginOutputDoesNotCorruptTheProtocol(t *testing.T) {
	b, stdout, stderr := startHost(t, nil)
	var got string
	if err := b.Call(context.Background(), "test.noise", nil, &got); err != nil {
		t.Fatal(err)
	}
	if got != "quiet result" {
		t.Fatalf("got %q", got)
	}
	if err := b.Call(context.Background(), "test.echo", "next", nil); err != nil {
		t.Fatal(err)
	}
	// Output is copied asynchronously; Close waits for the host to exit and the copy to finish.
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"echo from plugin", "child process output"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout lacks %q: %q", want, stdout.String())
		}
	}
	if !strings.Contains(stderr.String(), "warning from plugin") {
		t.Errorf("stderr lacks the warning: %q", stderr.String())
	}
}

func TestConcurrentCallsAreSerialized(t *testing.T) {
	b, _, _ := startHost(t, nil)
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var got float64
			if err := b.Call(context.Background(), "test.echo", i, &got); err != nil {
				errs <- err
				return
			}
			if got != float64(i) {
				errs <- fmt.Errorf("call %d got %v", i, got)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// testPHP returns PICO_TEST_PHP when set, so the suite can run on another PHP version, or php from PATH.
func testPHP(t *testing.T) string {
	t.Helper()
	if php := os.Getenv("PICO_TEST_PHP"); php != "" {
		return php
	}
	php, err := exec.LookPath("php")
	if err != nil {
		t.Fatalf("PHP is required: %v", err)
	}
	return php
}

type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
