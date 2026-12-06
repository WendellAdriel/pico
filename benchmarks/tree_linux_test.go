//go:build linux

package benchmarks

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

const childMemory = 48 << 20

// TestMain lets the test binary act as the parent and child processes measured below.
func TestMain(m *testing.M) {
	switch os.Getenv("PICO_TREE_HELPER") {
	case "parent":
		var children []*exec.Cmd
		for range 2 {
			child := exec.CommandContext(context.Background(), os.Args[0]) // #nosec G204 G702 -- the test binary starts itself.
			child.Env = append(os.Environ(), "PICO_TREE_HELPER=child")
			if err := child.Start(); err != nil {
				os.Exit(1)
			}
			children = append(children, child)
		}
		for _, child := range children {
			_ = child.Wait()
		}
		os.Exit(0)
	case "child":
		memory := make([]byte, childMemory)
		for i := range memory {
			memory[i] = 1
		}
		time.Sleep(400 * time.Millisecond)
		_ = memory[len(memory)-1]
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestSampleTreeSumsChildProcesses(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), os.Args[0]) // #nosec G204 G702 -- the test binary starts itself.
	cmd.Env = append(os.Environ(), "PICO_TREE_HELPER=parent")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := sampleTree(cmd.Process.Pid, false)
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	treeKB, largestKB := stop(), maxRSSKB(cmd.ProcessState)

	if treeKB < 2*childMemory/1024 {
		t.Fatalf("tree RSS is %d KB, want at least both children's %d KB", treeKB, 2*childMemory/1024)
	}
	if largestKB >= treeKB {
		t.Fatalf("largest process %d KB should be below the tree sum %d KB", largestKB, treeKB)
	}
}

// A process started from a large one keeps the parent's memory high-water mark across execve on Linux, so the
// bench must not report its own size as the tool's.
func TestToolMemoryExcludesTheBenchProcess(t *testing.T) {
	grown := make([]byte, 200<<20)
	for i := range grown {
		grown[i] = 1
	}
	suite := &Suite{Tool: Tool{Name: "true", Argv: []string{"/bin/true"}}}
	run, err := suite.exec(t.Context(), t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if run.MaxRSSKB > 50<<10 || run.TreeRSSKB > 50<<10 {
		t.Errorf("/bin/true measured at %d KB largest, %d KB tree: the bench's own %d MB leaked in", run.MaxRSSKB, run.TreeRSSKB, len(grown)>>20)
	}
	if run.MaxRSSKB <= 0 {
		t.Errorf("no peak RSS recorded: %d KB", run.MaxRSSKB)
	}
	_ = grown[len(grown)-1]
}
