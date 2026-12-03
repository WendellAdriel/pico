package vcs

import (
	"errors"
	"strings"
	"testing"
)

// Composer's Perforce port check: [tcp|ssl:][host:]port, never an rsh or jsh command.
func TestPerforcePortCheck(t *testing.T) {
	for port, want := range map[string]bool{
		"1666": true, "perforce:1666": true, "ssl:p4.example.com:1666": true, "tcp6:[::1]:1666": true,
		"rsh:p4d -i": false, " JSH :x": false, "host:port:extra": false, "-p:1666": false,
	} {
		if got := validP4Port(port); got != want {
			t.Errorf("%q: got %v", port, got)
		}
	}
	_, err := NewPerforce(svnEnv(t, &scriptedIO{}, ""), nil, "rsh:p4d -i", t.TempDir())
	if err == nil || err.Error() != "Invalid Perforce port (rsh:p4d -i), it must be of the form [tcp|ssl:][host:]port" {
		t.Errorf("rsh port: %v", err)
	}
}

// The downloader never reads local changes, says so, and refuses a dash reference before p4 runs.
func TestPerforceDownloaderLocalChangesAndDashReferences(t *testing.T) {
	io := &scriptedIO{}
	d := NewPerforceDownloader(svnEnv(t, io, ""))
	if err := d.Prepare(t.Context(), "update", SourcePackage{}, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(io.out.String(), "Perforce driver does not check for local changes before overriding") {
		t.Errorf("output: %q", io.out.String())
	}
	want := "Invalid source reference detected. Reference must not start with a -, given: -//depot@1"
	if err := d.Install(t.Context(), svnPackage("1666", "-//depot@1"), t.TempDir()); err == nil || err.Error() != want {
		t.Errorf("install: %v", err)
	}
	var missing *MissingToolError
	env := svnEnv(t, io, "")
	env.Environ = []string{"PATH=" + t.TempDir(), "P4USER=t"}
	p, err := NewPerforce(env, nil, "1666", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Login(t.Context()); !errors.As(err, &missing) || missing.Tool != "p4" {
		t.Errorf("missing p4: %v", err)
	}
}
