package script

import (
	"encoding/json"
	"io"
	"os"
	"slices"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// releasingRunner records the PHP callbacks it runs and when the dispatcher releases it.
type releasingRunner struct{ log []string }

func (r *releasingRunner) Run(_ *Dispatcher, _ *Event, callable string) (int, error) {
	r.log = append(r.log, callable)
	return 0, nil
}

func (r *releasingRunner) Release() error {
	r.log = append(r.log, "release")
	return nil
}

type idlePlugins struct{}

func (idlePlugins) Listening(string) bool { return false }
func (idlePlugins) Begin(*Dispatcher, *Event) (int, []PluginListener, error) {
	return 0, nil, nil
}
func (idlePlugins) Call(*Dispatcher, *Event, int, int) (int, bool, error) { return 0, false, nil }
func (idlePlugins) End(*Dispatcher, int) (json.RawMessage, error)         { return nil, nil }

// The host stops before the scripts that follow the last PHP callback a command can still run, and stays
// while a later event, through a script it references, or a plugin can still call into it.
func TestTheHostStopsAfterTheLastPHPCallback(t *testing.T) {
	for _, test := range []struct {
		name    string
		scripts string
		plugins bool
		want    []string
	}{
		{"command lines after the last callback", `{"post-autoload-dump": ["App\\Hook::run", "true"]}`, false,
			[]string{"App\\Hook::run", "release"}},
		{"no callback at all", `{"post-autoload-dump": ["true"]}`, false, []string{"release"}},
		{"a later callback in the same event", `{"post-autoload-dump": ["true", "App\\Hook::run"]}`, false,
			[]string{"App\\Hook::run"}},
		{"a later event's referenced callback", `{"post-autoload-dump": ["App\\Hook::run", "true"],
			"post-install-cmd": "@later", "later": ["true", "App\\Hook::later"]}`, false, []string{"App\\Hook::run"}},
		{"a later event's command class", `{"post-autoload-dump": ["App\\Hook::run", "true"],
			"post-create-project-cmd": "App\\SetupCommand"}`, false, []string{"App\\Hook::run"}},
		{"a file download listener, which the audit can reach", `{"post-autoload-dump": ["App\\Hook::run", "true"],
			"pre-file-download": "App\\Hook::download"}`, false, []string{"App\\Hook::run"}},
		{"a later @composer call", `{"post-autoload-dump": ["App\\Hook::run", "true"],
			"post-install-cmd": "@composer --version"}`, false, []string{"App\\Hook::run", "release"}},
		{"loaded plugins", `{"post-autoload-dump": ["App\\Hook::run", "true"]}`, true, []string{"App\\Hook::run"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			scripts, err := phpjson.Decode([]byte(test.scripts), true)
			if err != nil {
				t.Fatal(err)
			}
			runner := &releasingRunner{}
			d := &Dispatcher{
				IO: &ui.IO{Out: io.Discard, Err: io.Discard}, Dir: t.TempDir(), Env: NewEnvironment(os.Environ()),
				Stdout: io.Discard, Stderr: io.Discard, RunScripts: true, Scripts: scripts.(*phpjson.Array), PHPCode: runner,
			}
			if test.plugins {
				d.Plugins = idlePlugins{}
			}
			if _, err := d.Dispatch(&Event{Name: "post-autoload-dump"}); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(runner.log, test.want) {
				t.Errorf("got %q, want %q", runner.log, test.want)
			}
		})
	}
}
