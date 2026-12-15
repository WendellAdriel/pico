package parity

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestComposerCases runs every case against the pinned Composer. It fails, never skips,
// when PHP or the pinned PHAR is unavailable, so an unrun oracle cannot look like a pass.
func TestComposerCases(t *testing.T) {
	oracle := pinnedOracle(t)
	// Composer wraps error boxes to the terminal width, so a long temp path, as on macOS, would split the
	// messages the cases look for.
	oracle.Env = append(oracle.Env, "COLUMNS=1000")
	cases, err := LoadCases(filepath.Join("testdata", "cases"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no cases found")
	}

	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			project := t.TempDir()
			if err := c.Prepare(project); err != nil {
				t.Fatal(err)
			}
			oracle := oracle
			oracle.Home = t.TempDir()

			for i, args := range append(slices.Clone(c.Setup), c.Before...) {
				if i == len(c.Setup) {
					oracle.Env = withCaseEnv(oracle.Env, c.Env, project)
				}
				result := mustRun(t, oracle, project, args)
				if result.ExitCode != 0 {
					t.Fatalf("setup %v exited %d:\n%s", args, result.ExitCode, result.Stderr)
				}
			}
			if len(c.Before) == 0 {
				oracle.Env = withCaseEnv(oracle.Env, c.Env, project)
			}
			if err := c.RemovePaths(project); err != nil {
				t.Fatal(err)
			}
			oracle.Stdin = c.Stdin
			result := mustRun(t, oracle, project, c.Run)
			for _, problem := range c.Expect.Check(result, project, true) {
				t.Error(problem)
			}
			if t.Failed() {
				t.Logf("composer %s output:\n%s%s", strings.Join(c.Run, " "), result.Stdout, result.Stderr)
			}
		})
	}
}

func pinnedOracle(t *testing.T) Oracle {
	t.Helper()
	php, err := exec.LookPath("php")
	if err != nil {
		t.Fatalf("PHP is required to run the Composer oracle: %v", err)
	}
	root, err := RootDir()
	if err != nil {
		t.Fatal(err)
	}
	pin, err := LoadPin(filepath.Join(root, "tests", "parity", "COMPOSER_PIN.json"))
	if err != nil {
		t.Fatal(err)
	}
	phar, err := EnsurePhar(context.Background(), pin, filepath.Join(root, ".cache", "oracle"))
	if err != nil {
		t.Fatalf("the pinned Composer %s is required: %v", pin.Version, err)
	}
	return Oracle{PHP: php, Phar: phar, Env: []string{"COMPOSER_DISABLE_NETWORK=1"}}
}

func mustRun(t *testing.T, oracle Oracle, dir string, args []string) Result {
	t.Helper()
	if err := os.MkdirAll(oracle.Home, 0o755); err != nil {
		t.Fatal(err)
	}
	result, err := oracle.Run(context.Background(), dir, args...)
	if err != nil || !result.Ran {
		t.Fatalf("composer %v did not run: %v", args, err)
	}
	return result
}

func TestExpectCheckReportsOnlyRequestedMismatches(t *testing.T) {
	project := t.TempDir()
	lock := `{"packages":[{"name":"acme/lib","version":"1.0.0"}],"packages-dev":[{"name":"acme/tool","version":"2.0.0"}]}`
	if err := os.WriteFile(filepath.Join(project, "composer.lock"), []byte(lock), 0o644); err != nil {
		t.Fatal(err)
	}
	result := Result{Ran: true, ExitCode: 0, Stdout: "Nothing to install"}

	tests := []struct {
		name   string
		expect Expect
		want   []string
	}{
		{"matching dev lock alone", Expect{LockedDev: map[string]string{"acme/tool": "2.0.0"}}, nil},
		{"wrong locked version", Expect{Locked: map[string]string{"acme/lib": "1.1.0"}}, []string{`locked acme/lib is "1.0.0", want "1.1.0"`}},
		{"exit code and missing file", Expect{ExitCode: 2, Files: []string{"vendor/autoload.php"}}, []string{"exit code 0, want 2", "missing vendor/autoload.php"}},
		{"oracle wording", Expect{OracleOutputContains: []string{"Lock file"}}, []string{`output does not contain "Lock file"`}},
		{"both tools' wording", Expect{OutputContains: []string{"Nothing to install", "Lock file"}, OutputLacks: []string{"Nothing", "Exception"}},
			[]string{`output does not contain "Lock file"`, `output contains "Nothing"`}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := test.expect.Check(result, project, true)
			if strings.Join(got, "\n") != strings.Join(test.want, "\n") {
				t.Fatalf("got %q, want %q", got, test.want)
			}
		})
	}
}

// withCaseEnv is env with the case's variables added, {project} replaced by the project folder.
func withCaseEnv(env []string, caseEnv map[string]string, project string) []string {
	env = slices.Clone(env)
	for name, value := range caseEnv {
		env = append(env, name+"="+strings.ReplaceAll(value, "{project}", project))
	}
	return env
}
