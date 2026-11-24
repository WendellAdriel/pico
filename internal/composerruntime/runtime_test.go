package composerruntime

import (
	"os"
	"sync"
	"testing"
)

func TestConcurrentInstallsShareOneRuntime(t *testing.T) {
	dir := t.TempDir()
	const runs = 4
	results := make([]Paths, runs)
	errs := make([]error, runs)
	var wg sync.WaitGroup
	for i := range runs {
		wg.Go(func() { results[i], errs[i] = Install(dir) })
	}
	wg.Wait()
	for i := range runs {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if results[i] != results[0] {
			t.Fatalf("run %d got %+v, want %+v", i, results[i], results[0])
		}
	}
	if _, err := os.Stat(results[0].Host); err != nil {
		t.Fatal(err)
	}
	again, err := Install(dir)
	if err != nil || again != results[0] {
		t.Fatalf("a later install got %+v, %v", again, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("the store folder holds %d entries, want only the runtime", len(entries))
	}
}
