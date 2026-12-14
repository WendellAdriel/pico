package parity

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// TestScriptCommandClassesDescribeLikeComposer checks list and help for scripts that name a Symfony command
// class, with and without a namespace: Composer's doRun adds the class itself as the script's command.
func TestScriptCommandClassesDescribeLikeComposer(t *testing.T) {
	oracle := pinnedOracle(t)
	oracle.Env = append(oracle.Env, "COLUMNS=80")
	pico := buildPico(t)
	normalize := newNormalizer(oracle.Phar, pico)
	cases, err := LoadCases(filepath.Join("testdata", "cases"))
	if err != nil {
		t.Fatal(err)
	}
	// Keyed by fixture, or by case for a case with its own files. A project that fails to load keeps the
	// descriptions composer.json gives.
	commands := map[string][]string{
		"scripts": {"hello-class"}, "scripts-bare-class": {"greet", "zero", "fallback", "not-command"},
		"scripts-class-invalid-project": {"test"},
	}
	for _, c := range cases {
		key := c.Fixture
		if key == "" {
			key = c.ID
		}
		names, ok := commands[key]
		if !ok {
			continue
		}
		delete(commands, key)
		project := t.TempDir()
		if err := c.Prepare(project); err != nil {
			t.Fatal(err)
		}
		// The fixtures need their classes installed; the invalid project cannot install.
		if c.Fixture != "" {
			setup := oracle
			setup.Home = t.TempDir()
			if result := mustRun(t, setup, project, []string{"install"}); result.ExitCode != 0 {
				t.Fatalf("composer install exited %d:\n%s", result.ExitCode, result.Stderr)
			}
		}
		runs := [][]string{{"list", "--format=json"}, {"list", "--raw"}}
		for _, name := range names {
			runs = append(runs, []string{"help", name, "--format=json"}, []string{"help", name, "--format=md"})
		}
		for _, args := range runs {
			t.Run(key+" "+strings.Join(args, " "), func(t *testing.T) {
				composerOracle, picoOracle := oracle, Oracle{PHP: pico, Env: oracle.Env}
				composerOracle.Home, picoOracle.Home = t.TempDir(), t.TempDir()
				want := mustRun(t, composerOracle, project, args)
				got, err := picoOracle.runBinary(context.Background(), project, args...)
				if err != nil {
					t.Fatal(err)
				}
				if got.ExitCode != want.ExitCode {
					t.Errorf("exit code %d, Composer %d\npico: %s%s\ncomposer: %s%s", got.ExitCode, want.ExitCode, got.Stdout, got.Stderr, want.Stdout, want.Stderr)
				}
				compareText(t, "stdout", withoutPicoOptions(normalize.apply(got.Stdout)), picoWording(normalize.apply(want.Stdout)))
				compareText(t, "stderr", normalize.apply(got.Stderr), picoWording(normalize.apply(want.Stderr)))
			})
		}
	}
	for key := range commands {
		t.Errorf("no case or fixture %s", key)
	}
}
