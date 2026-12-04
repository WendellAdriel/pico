package store

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Disk reuse is the allocated blocks of each linked content file times its links beyond the store's own,
// and every content file counts once on disk however many trees use it.
func TestStatusCountsDiskReuseFromLinks(t *testing.T) {
	s := openStore(t)
	big := strings.Repeat("x", 20000)
	used := importFiles(t, s, map[string]string{"big": big, "small": "s"})
	importFiles(t, s, map[string]string{"other": "o", "small": "s"})
	project, cloned, gone := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "removed")
	for path, mode := range map[string]Mode{project: Hardlink, cloned: Clone, gone: Clone} {
		if err := s.Lease(path, []string{used.ID()}, mode); err != nil {
			t.Fatal(err)
		}
	}
	stored := s.filePath(used.Files[0].SHA256)
	for _, name := range []string{"a", "b"} {
		if err := os.Link(stored, filepath.Join(project, name)); err != nil {
			t.Fatal(err)
		}
	}
	var st syscall.Stat_t
	if err := syscall.Stat(stored, &st); err != nil {
		t.Fatal(err)
	}
	status, err := s.Status()
	if err != nil {
		t.Fatal(err)
	}
	if want := st.Blocks * 512 * 2; status.ReusedBytes != want {
		t.Errorf("reused %d bytes, want %d", status.ReusedBytes, want)
	}
	if status.Packages != 2 || status.Unused != 1 || status.Files != 3 || status.StaleLeases != 1 ||
		status.Projects[Hardlink] != 1 || status.Projects[Clone] != 1 {
		t.Errorf("status = %+v", status)
	}
	for _, e := range status.Entries {
		if e.ID == used.ID() && (e.Projects != 2 || e.DiskBytes < st.Blocks*512) {
			t.Errorf("entry = %+v", e)
		}
	}
}

// Delete checks every ID against live leases before it removes anything.
func TestDeleteRefusesATreeAProjectUses(t *testing.T) {
	s := openStore(t)
	free := importFiles(t, s, map[string]string{"a": "free"})
	leased := importFiles(t, s, map[string]string{"a": "leased"})
	project := t.TempDir()
	if err := s.Lease(project, []string{leased.ID()}, Hardlink); err != nil {
		t.Fatal(err)
	}
	if err := s.Remember("key", leased.ID(), Computed); err != nil {
		t.Fatal(err)
	}
	err := s.Delete(context.Background(), []string{free.ID(), leased.ID()}, false)
	if inUse, ok := errors.AsType[*InUseError](err); !ok || inUse.ID != leased.ID() || len(inUse.Projects) != 1 {
		t.Fatalf("err = %v", err)
	}
	if _, ok, _ := s.Entry(free.ID()); !ok {
		t.Fatal("a refused delete removed another package")
	}
	if err := s.Delete(context.Background(), []string{leased.ID()}, true); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Entry(leased.ID()); ok {
		t.Error("--force kept the package")
	}
	if _, ok, _ := s.Resolve("key"); ok {
		t.Error("the deleted package kept its key")
	}
	if err := s.Delete(context.Background(), []string{leased.ID()}, false); !errors.Is(err, ErrNoPackage) {
		t.Errorf("deleting it again: %v", err)
	}
}

// Verify reports damaged records and keys with credentials without changing the store; repair removes them.
func TestVerifyReportsAndRepairRemoves(t *testing.T) {
	s := openStore(t)
	entry := importFiles(t, s, map[string]string{"a": "a"})
	damaged := importFiles(t, s, map[string]string{"b": "b"})
	index, err := s.packagePath(damaged.ID())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(index, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	secret := "dist zip https://user:hunter2@repo.example/a.zip?x=1&access_token=tok123 1.0.0 " // #nosec G101 -- a fake credential.
	if err := s.Remember(secret, entry.ID(), Computed); err != nil {
		t.Fatal(err)
	}
	problems, err := s.Verify()
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 2 || problems[0].ID != damaged.ID() || problems[1].Host != "repo.example" {
		t.Fatalf("problems = %+v", problems)
	}
	for _, p := range problems {
		if strings.Contains(p.String(), "hunter2") || strings.Contains(p.String(), "tok123") {
			t.Errorf("the report shows a credential: %s", p)
		}
	}
	if _, err := os.Stat(index); err != nil {
		t.Fatal("verify removed the damaged index")
	}
	if _, err := s.Repair(context.Background()); err != nil {
		t.Fatal(err)
	}
	if problems, err := s.Verify(); err != nil || len(problems) != 0 {
		t.Fatalf("after repair: %+v, %v", problems, err)
	}
	if _, ok, _ := s.Entry(entry.ID()); !ok {
		t.Error("repair removed a sound package")
	}
}

// An export holds no credentials even when the store's key records do, and import refuses an export
// whose key carries one, recording no key from it.
func TestExportsCarryNoCredentials(t *testing.T) {
	from := openStore(t)
	entry := importFiles(t, from, map[string]string{"a": "a"})
	secret := "dist zip https://user:hunter2@repo.example/a.zip?access_token=tok123 1.0.0 " // #nosec G101 -- a fake credential.
	clean := "dist zip https://repo.example/a.zip 1.0.0 "
	if err := from.Remember(secret, entry.ID(), Computed); err != nil {
		t.Fatal(err)
	}
	var export bytes.Buffer
	if _, err := from.Export(&export, []string{entry.ID()}); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(export.Bytes(), []byte("hunter2")) || bytes.Contains(export.Bytes(), []byte("tok123")) {
		t.Fatal("the export holds a credential")
	}
	to := openStore(t)
	if _, err := to.ImportExport(bytes.NewReader(export.Bytes())); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := to.Resolve(clean); !ok {
		t.Fatal("the cleaned key did not arrive")
	}

	// An export from elsewhere that kept the credential: rewrite the key entry.
	var tampered bytes.Buffer
	tr, tw := tar.NewReader(bytes.NewReader(export.Bytes())), tar.NewWriter(&tampered)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(tr)
		if strings.HasPrefix(header.Name, "keys/") {
			header.Name = "keys/" + hashName(secret)
			data = bytes.Replace(data, []byte(clean), []byte(secret), 1)
			header.Size = int64(len(data))
		}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write(data)
	}
	_ = tw.Close()
	fresh := openStore(t)
	_, err := fresh.ImportExport(&tampered)
	if credential, ok := errors.AsType[*CredentialError](err); !ok || credential.URL != "https://repo.example/a.zip" || credential.Kind != "an access_token" {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "tok123") || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("the error shows the credential: %v", err)
	}
	if _, ok, _ := fresh.Resolve(secret); ok {
		t.Error("the refused import recorded the key")
	}
}

// Reading a read-only store writes nothing and works; changing it fails.
func TestReadOnlyStore(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to read-only directories")
	}
	s := openStore(t)
	importFiles(t, s, map[string]string{"a": "a"})
	base := filepath.Dir(s.Root())
	readOnly(t, base)
	r := OpenExisting(base)
	unlock, err := r.Shared(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	status, statusErr := r.Status()
	problems, verifyErr := r.Verify()
	_ = unlock()
	if statusErr != nil || verifyErr != nil || status.Packages != 1 || len(problems) != 0 {
		t.Fatalf("status %+v (%v), problems %v (%v)", status, statusErr, problems, verifyErr)
	}
	if _, err := r.Prune(context.Background(), time.Now(), 0); err == nil {
		t.Error("prune changed a read-only store")
	}
	// A store that does not exist reads as empty and is not created.
	missing := filepath.Join(t.TempDir(), "none")
	if status, err := OpenExisting(missing).Status(); err != nil || status.Packages != 0 {
		t.Errorf("missing store: %+v, %v", status, err)
	}
	if _, err := os.Stat(missing); err == nil {
		t.Error("reading a missing store created it")
	}
}

// Installs that hold the shared lock while they import, materialize and lease never lose files to a
// prune or a forced delete of every package running at the same time.
func TestConcurrentInstallsSurvivePruneAndDelete(t *testing.T) {
	s := openStore(t)
	importFiles(t, s, map[string]string{"v": "victim"})
	ctx := context.Background()
	var wg sync.WaitGroup
	done := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			default:
			}
			if _, err := s.Prune(ctx, time.Now(), 0); err != nil {
				t.Error(err)
				return
			}
			status, err := s.Status()
			if err != nil {
				t.Error(err)
				return
			}
			for _, e := range status.Entries {
				if err := s.Delete(ctx, []string{e.ID}, true); err != nil && !errors.Is(err, ErrNoPackage) {
					t.Error(err)
				}
			}
		}
	}()
	projects := make([]string, 8)
	var installs sync.WaitGroup
	for i := range projects {
		installs.Add(1)
		go func() {
			defer installs.Done()
			projects[i] = t.TempDir()
			unlock, err := s.Shared(ctx)
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = unlock() }()
			entry, err := s.Import(stage(t, s, map[string]string{"shared": "shared", "own": fmt.Sprint(i)}), "")
			if err == nil {
				_, err = s.Materialize(entry, filepath.Join(projects[i], "vendor"), Copy, 2)
			}
			if err == nil {
				err = s.Lease(projects[i], []string{entry.ID()}, Copy)
			}
			if err != nil {
				t.Error(err)
			}
		}()
	}
	installs.Wait()
	close(done)
	wg.Wait()
	for i, project := range projects {
		if data, err := os.ReadFile(filepath.Join(project, "vendor", "own")); err != nil || string(data) != fmt.Sprint(i) {
			t.Errorf("project %d: %q, %v", i, data, err)
		}
	}
	if problems, err := s.Verify(); err != nil || len(problems) != 0 {
		t.Fatalf("store after the race: %+v, %v", problems, err)
	}
}

// readOnly takes write permission from everything under dir until the test ends.
func readOnly(t *testing.T, dir string) {
	t.Helper()
	chmod := func(mode func(os.FileMode) os.FileMode) error {
		return filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			return os.Chmod(p, mode(info.Mode().Perm())) // #nosec G122 -- the test's own temp dir.
		})
	}
	t.Cleanup(func() { _ = chmod(func(m os.FileMode) os.FileMode { return m | 0o200 }) })
	if err := chmod(func(m os.FileMode) os.FileMode { return m &^ 0o222 }); err != nil {
		t.Fatal(err)
	}
}
