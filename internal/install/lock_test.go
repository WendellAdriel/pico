package install

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A second run waits while the first holds the project.
func TestLockProjectExcludesASecondRun(t *testing.T) {
	vendor := t.TempDir()
	unlock, err := LockProject(t.Context(), vendor)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := LockProject(ctx, vendor); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second lock: %v", err)
	}
	if err := unlock(); err != nil {
		t.Fatal(err)
	}
	again, err := LockProject(t.Context(), vendor)
	if err != nil {
		t.Fatal(err)
	}
	_ = again()
}
