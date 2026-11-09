package inventory

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/WendellAdriel/pico/tests/parity"
)

// TestCommandTableIsCurrent fails when the generated CLI command table no longer matches the pinned PHAR.
func TestCommandTableIsCurrent(t *testing.T) {
	env, err := LoadEnvironment(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want, err := CommandTable(context.Background(), env.PHP, env.Phar, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, err := parity.RootDir()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, CommandTablePath))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Error(CommandTablePath + " is stale; run: go run ./tests/parity/inventory/cmd/inventory commands")
	}
}
