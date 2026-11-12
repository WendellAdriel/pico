package testphp

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/tests/parity"
)

// SourceFiles reads the files under dir in the Composer source at the pinned commit, keyed by their path
// relative to dir. The checkout is COMPOSER_SOURCE, or ../composer beside this repository, and must
// contain the pinned commit; reading the commit rather than the worktree keeps unreleased changes out.
func SourceFiles(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	root, err := parity.RootDir()
	if err != nil {
		t.Fatal(err)
	}
	pin, err := parity.LoadPin(filepath.Join(root, "tests", "parity", "COMPOSER_PIN.json"))
	if err != nil {
		t.Fatal(err)
	}
	source := os.Getenv("COMPOSER_SOURCE")
	if source == "" {
		source = filepath.Join(root, "..", "composer")
	}
	dir = strings.TrimSuffix(dir, "/") + "/"
	list, err := exec.CommandContext(t.Context(), "git", "-C", source, "ls-tree", "-r", "--name-only", pin.Commit, dir).Output() // #nosec G204 G702 -- the pinned commit and a test path.
	if err != nil {
		t.Fatalf("the Composer source at %s must contain the pinned commit %s (set COMPOSER_SOURCE): %v", source, pin.Commit, err)
	}
	paths := strings.Fields(string(list))
	if len(paths) == 0 {
		t.Fatalf("no files under %s in Composer %s", dir, pin.Version)
	}
	var request bytes.Buffer
	for _, path := range paths {
		fmt.Fprintf(&request, "%s:%s\n", pin.Commit, path)
	}
	cmd := exec.CommandContext(t.Context(), "git", "-C", source, "cat-file", "--batch") // #nosec G204 G702 -- fixed arguments.
	cmd.Stdin = &request
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("git cat-file: %v", err)
	}
	reader := bufio.NewReader(bytes.NewReader(output))
	files := make(map[string][]byte, len(paths))
	for _, path := range paths {
		header, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("git cat-file %s: %v", path, err)
		}
		fields := strings.Fields(header)
		size, err := strconv.Atoi(fields[len(fields)-1])
		if err != nil {
			t.Fatalf("git cat-file %s: %q", path, header)
		}
		content := make([]byte, size+1)
		if _, err := io.ReadFull(reader, content); err != nil {
			t.Fatalf("git cat-file %s: %v", path, err)
		}
		files[strings.TrimPrefix(path, dir)] = content[:size]
	}
	return files
}
