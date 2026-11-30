package ui

import "testing"

func TestNameProjectFilesUsesTheProjectsFiles(t *testing.T) {
	t.Cleanup(func() { projectFiles.Store(nil) })
	text := "Updates composer.lock from composer.json. Also validate the composer.json of all installed dependencies"
	if got, want := NameProjectFiles(text), "Updates pico.lock from pico.yaml. Also validate the composer.json of all installed dependencies"; got != want {
		t.Fatalf("without a project: %q, want %q", got, want)
	}
	SetProjectFiles(ProjectFiles{Manifest: "composer.json", Lock: "composer.lock"})
	if got := NameProjectFiles(text); got != text {
		t.Fatalf("in a composer.json project: %q, want it unchanged", got)
	}
}
