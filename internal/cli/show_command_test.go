package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// show stops with a clear error for the modes that need remote metadata, which Pico cannot read yet.
func TestShowRejectsRemoteModes(t *testing.T) {
	dir := installProject(t, nil, "library")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"show", "--latest"}, "Pico cannot look up the latest versions yet"},
		{[]string{"show", "--outdated"}, "Pico cannot look up the latest versions yet"},
		{[]string{"outdated"}, `The "outdated" command is not implemented`},
		{[]string{"show", "--all"}, "Pico cannot list the available packages yet"},
		{[]string{"show", "--available"}, "Pico cannot list the available packages yet"},
	} {
		r := runApp(t, c.args, inDir(dir))
		if r.code != 1 || !strings.Contains(strings.Join(strings.Fields(r.stderr), " "), c.want) {
			t.Errorf("%v: code %d\n%s", c.args, r.code, r.stderr)
		}
	}
}

// Without composer.lock, show --locked lists the packages pico.lock holds.
func TestShowLockedReadsPicoLock(t *testing.T) {
	dir := installProject(t, nil, "library")
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	if err := os.Remove(filepath.Join(dir, "composer.lock")); err != nil {
		t.Fatal(err)
	}
	r := runApp(t, []string{"show", "--locked", "--name-only"}, inDir(dir))
	if r.code != 0 || r.stdout != "acme/lib\n" {
		t.Fatalf("code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

// A package whose folder is gone shows a null path, where Composer stops with a TypeError.
func TestShowPathOfMissingFolder(t *testing.T) {
	dir := installProject(t, nil, "library")
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	if err := os.RemoveAll(filepath.Join(dir, "vendor", "acme", "lib")); err != nil {
		t.Fatal(err)
	}
	r := runApp(t, []string{"show", "--path"}, inDir(dir))
	if r.code != 0 || r.stdout != "acme/lib null\n" {
		t.Fatalf("code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestRelativeTime(t *testing.T) {
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		release time.Time
		want    string
	}{
		{time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC), "today"},
		{time.Date(2026, 11, 16, 23, 0, 0, 0, time.UTC), "this week"},
		{time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC), "last week"},
		{time.Date(2026, 11, 3, 12, 0, 1, 0, time.UTC), "last week"},
		{time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC), "2 weeks ago"},
		{time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC), "4 weeks ago"},
		{time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC), "1 month ago"},
		{time.Date(2026, 10, 31, 13, 0, 0, 0, time.UTC), "2 weeks ago"},
		{time.Date(2026, 2, 28, 12, 0, 0, 0, time.UTC), "8 months ago"},
		{time.Date(2026, 1, 18, 0, 0, 0, 0, time.UTC), "9 months ago"},
		{time.Date(2025, 11, 17, 12, 0, 0, 0, time.UTC), "1 year ago"},
		{time.Date(2020, 1, 15, 10, 0, 0, 0, time.UTC), "6 years ago"},
	} {
		if got := relativeTime(c.release, now); got != c.want {
			t.Errorf("relativeTime(%s) = %q, want %q", c.release, got, c.want)
		}
	}
}

func TestShowDrawsPicosLayoutOnAColorTerminal(t *testing.T) {
	dir := installProject(t, nil, "library")
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	show := func(args ...string) string {
		t.Helper()
		r := runApp(t, append([]string{"show"}, args...), inDir(dir), withTerminals(), withEnv("TERM", "xterm-256color"))
		if r.code != 0 {
			t.Fatalf("show %v: code %d\n%s", args, r.code, r.stderr)
		}
		return ansi.Strip(r.stdout)
	}
	for args, want := range map[string][]string{
		"":         {"Installed packages", "  acme/lib"},
		"acme/lib": {"╭─ acme/lib", "Versions    * 1.0.0", "Type        library"},
		"--tree":   {"\n acme/lib 1.0.0"},
	} {
		got := show(strings.Fields(args)...)
		for _, line := range want {
			if !strings.Contains(got, line) {
				t.Errorf("show %s lacks %q:\n%s", args, line, got)
			}
		}
	}
	if r := runApp(t, []string{"show", "acme/lib"}, inDir(dir)); !strings.Contains(r.stdout, "name     : acme/lib") {
		t.Errorf("piped show must print Composer's lines:\n%s", r.stdout)
	}
}
