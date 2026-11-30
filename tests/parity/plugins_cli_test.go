package parity

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPluginCommandsDescribeLikeComposer compares the machine formats of list and help for plugin
// commands: a project's own plugin, and a global plugin inside a project and outside any project.
func TestPluginCommandsDescribeLikeComposer(t *testing.T) {
	oracle := pinnedOracle(t)
	oracle.Env = append(oracle.Env, "COLUMNS=80")
	pico := buildPico(t)
	fixture := pluginsFixture(t)
	normalize := newNormalizer(oracle.Phar, pico)

	// The plugins fixture installed by Composer, once as a project and once as COMPOSER_HOME.
	project := t.TempDir()
	global := t.TempDir()
	for _, dir := range []string{project, global} {
		if err := fixture.Prepare(dir); err != nil {
			t.Fatal(err)
		}
		setup := oracle
		setup.Home = t.TempDir()
		if result := mustRun(t, setup, dir, []string{"install"}); result.ExitCode != 0 {
			t.Fatalf("composer install exited %d:\n%s", result.ExitCode, result.Stderr)
		}
	}
	plain := t.TempDir()
	if err := os.WriteFile(filepath.Join(plain, "composer.json"), []byte(`{"name": "acme/plain"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()

	machine := [][]string{
		{"list", "--format=json"}, {"list", "--raw"},
		{"help", "acme-hello", "--format=json"}, {"help", "acme-hello", "--format=xml"}, {"help", "acme-hello", "--format=md"},
		{"help", "acme-wave", "--format=json"}, {"help", "acme-wave", "--format=xml"}, {"help", "acme-wave", "--format=md"},
	}
	for _, place := range []struct {
		name, dir string
		global    bool
	}{
		{"project plugin", project, false},
		{"global plugin in a project", plain, true},
		{"global plugin outside a project", outside, true},
	} {
		for _, args := range append(machine, []string{"acme-hello", "pico", "--shout"}) {
			t.Run(place.name+" "+strings.Join(args, " "), func(t *testing.T) {
				composerOracle, picoOracle := oracle, Oracle{PHP: pico, Env: oracle.Env}
				composerOracle.Home, picoOracle.Home = t.TempDir(), t.TempDir()
				if place.global {
					for _, home := range []string{composerOracle.Home, picoOracle.Home} {
						if err := os.CopyFS(filepath.Join(home, "composer"), os.DirFS(global)); err != nil {
							t.Fatal(err)
						}
					}
				}
				want := mustRun(t, composerOracle, place.dir, args)
				got, err := picoOracle.runBinary(context.Background(), place.dir, args...)
				if err != nil {
					t.Fatal(err)
				}
				if got.ExitCode != want.ExitCode {
					t.Errorf("exit code %d, Composer %d\npico: %s%s\ncomposer: %s%s", got.ExitCode, want.ExitCode, got.Stdout, got.Stderr, want.Stdout, want.Stderr)
				}
				compareText(t, "stdout", withoutPicoOptions(normalize.apply(got.Stdout)), picoWording(normalize.apply(want.Stdout)))
				// Outside any project, requiring the project fails with Composer's message.
				if place.dir == outside && args[0] == "acme-hello" {
					const missing = "could not find a composer.json file in "
					if !strings.Contains(want.Stderr, missing) || !strings.Contains(got.Stderr, missing) {
						t.Errorf("stderr lacks %q\npico: %s\ncomposer: %s", missing, got.Stderr, want.Stderr)
					}
				}
			})
		}
	}
}

// TestGlobalPluginsHearBuiltInCommandsOutsideAProject checks BaseCommand::initialize outside any project:
// the global Composer loads its plugins, which hear pre-command-run before the command runs.
func TestGlobalPluginsHearBuiltInCommandsOutsideAProject(t *testing.T) {
	oracle := pinnedOracle(t)
	pico := buildPico(t)
	global := t.TempDir()
	if err := pluginsFixture(t).Prepare(global); err != nil {
		t.Fatal(err)
	}
	setup := oracle
	setup.Home = t.TempDir()
	if result := mustRun(t, setup, global, []string{"install"}); result.ExitCode != 0 {
		t.Fatalf("composer install exited %d:\n%s", result.ExitCode, result.Stderr)
	}
	for _, args := range [][]string{{"validate"}, {"show", "-p"}, {"config", "--list"}, {"check-platform-reqs"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			outside := t.TempDir()
			composerOracle, picoOracle := oracle, Oracle{PHP: pico, Env: oracle.Env}
			composerOracle.Home, picoOracle.Home = t.TempDir(), t.TempDir()
			for _, home := range []string{composerOracle.Home, picoOracle.Home} {
				if err := os.CopyFS(filepath.Join(home, "composer"), os.DirFS(global)); err != nil {
					t.Fatal(err)
				}
			}
			want := mustRun(t, composerOracle, outside, args)
			got, err := picoOracle.runBinary(context.Background(), outside, args...)
			if err != nil {
				t.Fatal(err)
			}
			heard := "plugin pre-command-run " + args[0]
			if strings.Count(want.Stdout, heard) != 1 || strings.Count(got.Stdout, heard) != 1 {
				t.Errorf("want %q once from each tool\npico: %s%s\ncomposer: %s%s", heard, got.Stdout, got.Stderr, want.Stdout, want.Stderr)
			}
			if got.ExitCode != want.ExitCode {
				t.Errorf("exit code %d, Composer %d\npico: %s%s\ncomposer: %s%s", got.ExitCode, want.ExitCode, got.Stdout, got.Stderr, want.Stdout, want.Stderr)
			}
		})
	}
}

func pluginsFixture(t *testing.T) Case {
	t.Helper()
	cases, err := LoadCases(filepath.Join("testdata", "cases"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if c.ID == "plugins-command" {
			return c
		}
	}
	t.Fatal("the plugins-command case is missing")
	return Case{}
}
