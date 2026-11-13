package store

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"
)

// TestMain lets the tests rerun this binary as a second process that holds a lock or imports in a loop.
// The helper's store is its working directory.
func TestMain(m *testing.M) {
	if role := os.Getenv("PICO_STORE_HELPER"); role != "" {
		base, err := os.Getwd()
		if err == nil {
			err = helper(role, base)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func helper(role, base string) error {
	s, err := Open(base)
	if err != nil {
		return err
	}
	switch role {
	case "exclusive", "shared":
		lock := s.Shared
		if role == "exclusive" {
			lock = s.Exclusive
		}
		unlock, err := lock(context.Background())
		if err != nil {
			return err
		}
		fmt.Println("locked")
		_, _ = io.Copy(io.Discard, os.Stdin)
		return unlock()
	case "import-loop":
		for i := 0; ; i++ {
			dir, err := s.TempDir()
			if err != nil {
				return err
			}
			for j := range 20 {
				name := filepath.Join(dir, "src", strconv.Itoa(j)+".php")
				if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
					return err
				}
				if err := os.WriteFile(name, bytes.Repeat([]byte(strconv.Itoa(i*100+j)), 2000), 0o644); err != nil {
					return err
				}
			}
			if _, err := s.Import(dir, ""); err != nil {
				return err
			}
			if i == 0 {
				fmt.Println("locked")
			}
		}
	case "full-disk":
		limitFileSize(1024)
		export, err := os.Open(filepath.Join(base, "export.tar"))
		if err != nil {
			return err
		}
		defer func() { _ = export.Close() }()
		if err := s.ImportExport(export); err == nil {
			return errors.New("the import succeeded past the file size limit")
		}
		return nil
	}
	return fmt.Errorf("unknown helper role %q", role)
}

type helperProcess struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
}

func startHelper(t *testing.T, base, role string) *helperProcess {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^$") // #nosec G204 G702 -- reruns this test binary.
	cmd.Env = append(os.Environ(), "PICO_STORE_HELPER="+role)
	cmd.Dir = base
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || line != "locked\n" {
		t.Fatalf("helper said %q, %v", line, err)
	}
	return &helperProcess{cmd: cmd, stdin: stdin}
}

func (h *helperProcess) release(t *testing.T) {
	t.Helper()
	_ = h.stdin.Close()
	if err := h.cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestLocksAcrossProcesses(t *testing.T) {
	base := t.TempDir()
	s, err := Open(base)
	if err != nil {
		t.Fatal(err)
	}
	holder := startHelper(t, base, "exclusive")
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := s.Shared(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want a timeout while another process holds the exclusive lock", err)
	}
	holder.release(t)
	unlock, err := s.Shared(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	reader := startHelper(t, base, "shared")
	reader.release(t)
	_ = unlock()
}

func TestStoreSurvivesAKilledImporter(t *testing.T) {
	base := t.TempDir()
	importer := startHelper(t, base, "import-loop")
	time.Sleep(200 * time.Millisecond)
	if err := importer.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = importer.cmd.Wait()
	s, err := Open(base)
	if err != nil {
		t.Fatal(err)
	}
	if problems, err := s.Verify(); err != nil || len(problems) != 0 {
		t.Fatalf("problems after the crash: %v, %v", problems, err)
	}
	report, err := s.Prune(context.Background(), time.Now().Add(2*time.Hour), time.Nanosecond)
	if err != nil {
		t.Fatal(err)
	}
	if report.Packages == 0 {
		t.Fatal("the importer published nothing before it was killed")
	}
	if left, _ := os.ReadDir(filepath.Join(s.Root(), "tmp")); len(left) != 0 {
		t.Fatalf("prune left the crashed staging behind: %v", left)
	}
}

func TestReadOnlyStoreFailsWithoutPublishing(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs Unix permissions enforced")
	}
	s := openStore(t)
	dir := stage(t, s, map[string]string{"a": "a"})
	packages := filepath.Join(s.Root(), "packages")
	if err := os.Chmod(packages, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(packages, 0o755) })
	if _, err := s.Import(dir, ""); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("err = %v, want a permission error", err)
	}
	if entries, _ := os.ReadDir(packages); len(entries) != 0 {
		t.Fatal("a package was published into the read-only store")
	}
}

func TestFullDiskDuringImport(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("RLIMIT_FSIZE stands in for a full disk on Linux")
	}
	from := openStore(t)
	entry := importFiles(t, from, map[string]string{"big": string(bytes.Repeat([]byte("x"), 8192))})
	base := t.TempDir()
	var export bytes.Buffer
	if err := from.Export(&export, []string{entry.Integrity}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "export.tar"), export.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^$") // #nosec G204 G702 -- reruns this test binary.
	cmd.Env = append(os.Environ(), "PICO_STORE_HELPER=full-disk")
	cmd.Dir = base
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	s, err := Open(base)
	if err != nil {
		t.Fatal(err)
	}
	if storedFiles(t, s) != 0 {
		t.Fatal("a partial file was published")
	}
	if problems, err := s.Verify(); err != nil || len(problems) != 0 {
		t.Fatalf("%v %v", problems, err)
	}
}
