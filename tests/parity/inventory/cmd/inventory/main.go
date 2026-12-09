// Command inventory keeps the compatibility inventory in step with the pinned Composer.
//
//	go run ./tests/parity/inventory/cmd/inventory sync   add rows for new Composer items
//	go run ./tests/parity/inventory/cmd/inventory docs   write docs/compatibility.md and docs/differences.md
//	go run ./tests/parity/inventory/cmd/inventory commands   write the CLI's Composer command table
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/WendellAdriel/pico/tests/parity/inventory"
)

func main() {
	if len(os.Args) != 2 || (os.Args[1] != "sync" && os.Args[1] != "docs" && os.Args[1] != "commands") {
		_, _ = fmt.Fprintln(os.Stderr, "usage: inventory sync|docs|commands")
		os.Exit(2)
	}
	if err := run(context.Background(), os.Args[1]); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, mode string) error {
	root, pin, err := inventory.Pinned()
	if err != nil {
		return err
	}
	dir := filepath.Join(root, "tests", "parity", "inventory")
	rows, err := inventory.Load(dir)
	if err != nil {
		return err
	}

	if mode == "docs" {
		differences, err := inventory.LoadDifferences(dir)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(root, "docs", "compatibility.md"), []byte(inventory.CompatibilityPage(pin, rows, differences)), 0o644); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(root, "docs", "differences.md"), []byte(inventory.DifferencesPage(pin, differences)), 0o644)
	}

	env, err := inventory.LoadEnvironment(ctx)
	if err != nil {
		return err
	}
	workDir, err := os.MkdirTemp("", "pico-inventory-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(workDir) }()

	if mode == "commands" {
		table, err := inventory.CommandTable(ctx, env.PHP, env.Phar, workDir)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(root, filepath.FromSlash(inventory.CommandTablePath)), table, 0o644)
	}
	items, err := inventory.Extract(ctx, env.PHP, env.Phar, env.ComposerSource, env.Pin.Commit, workDir)
	if err != nil {
		return err
	}
	for area, names := range inventory.Stale(items, rows) {
		fmt.Printf("stale %s rows, review and remove by hand: %v\n", area, names)
	}
	added := inventory.Missing(items, rows)
	inventory.AddMissing(items, rows)
	for area, names := range added {
		fmt.Printf("added %d %s rows\n", len(names), area)
	}
	return inventory.Save(dir, rows)
}
