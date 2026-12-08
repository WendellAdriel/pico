package script

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/WendellAdriel/pico/internal/php"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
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
		event   string
	}{
		{"command lines after the last callback", `{"post-autoload-dump": ["App\\Hook::run", "true"]}`, false,
			[]string{"App\\Hook::run", "release"}, "post-autoload-dump"},
		{"no callback at all", `{"post-autoload-dump": ["true"]}`, false, []string{"release"}, "post-autoload-dump"},
		{"a later callback in the same event", `{"post-autoload-dump": ["true", "App\\Hook::run"]}`, false,
			[]string{"App\\Hook::run"}, "post-autoload-dump"},
		{"a later event's referenced callback", `{"post-autoload-dump": ["App\\Hook::run", "true"],
			"post-install-cmd": "@later", "later": ["true", "App\\Hook::later"]}`, false, []string{"App\\Hook::run"}, "post-autoload-dump"},
		{"a later event's command class", `{"post-autoload-dump": ["App\\Hook::run", "true"],
			"post-create-project-cmd": "App\\SetupCommand"}`, false, []string{"App\\Hook::run"}, "post-autoload-dump"},
		{"a file download listener, which the audit can reach", `{"post-autoload-dump": ["App\\Hook::run", "true"],
			"pre-file-download": "App\\Hook::download"}`, false, []string{"App\\Hook::run"}, "post-autoload-dump"},
		{"a later @composer call", `{"post-autoload-dump": ["App\\Hook::run", "true"],
			"post-install-cmd": "@composer --version"}`, false, []string{"App\\Hook::run", "release"}, "post-autoload-dump"},
		{"loaded plugins", `{"post-autoload-dump": ["App\\Hook::run", "true"]}`, true, []string{"App\\Hook::run"}, "post-autoload-dump"},
		{"an event a script references", `{"build": ["@post-autoload-dump", "App\\Hook::after"],
			"post-autoload-dump": ["App\\Hook::run", "true"]}`, false, []string{"App\\Hook::run", "App\\Hook::after"}, "build"},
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
			if _, err := d.Dispatch(&Event{Name: test.event}); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(runner.log, test.want) {
				t.Errorf("got %q, want %q", runner.log, test.want)
			}
		})
	}
}

// Release keeps the host while anything a later call reaches is in progress or held: a plugin call, a
// PHP call Pico is answering, a dispatch, plugins, or a Composer object a plugin built. Once nothing
// is, it stops the host.
func TestHostReleaseRefusesWhileTheHostIsInUse(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "bridge", "host.php"))
	if err != nil {
		t.Fatal(err)
	}
	bridge, err := php.Start(context.Background(), php.Options{PHP: testphp.Binary(), Script: script, Dir: t.TempDir(), Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bridge.Close() })
	h := &Host{bridge: bridge}
	for name, hold := range map[string]func() func(){
		"a plugin call":        func() func() { h.depth = 1; return func() { h.depth = 0 } },
		"an answered PHP call": func() func() { h.answering = &php.Session{}; return func() { h.answering = nil } },
		"a dispatch":           func() func() { h.dispatcher = &Dispatcher{}; return func() { h.dispatcher = nil } },
		"loaded plugins":       func() func() { h.pluginOptions = &PluginOptions{}; return func() { h.pluginOptions = nil } },
		"a plugin's Composer":  func() func() { h.slots = []*composerSlot{{}}; return func() { h.slots = nil } },
	} {
		release := hold()
		if err := h.Release(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var got map[string]any
		if h.bridge == nil || bridge.Call(context.Background(), "test.echo", map[string]any{"alive": true}, &got) != nil {
			t.Errorf("Release stopped the host during %s", name)
		}
		release()
	}
	if err := h.Release(); err != nil || h.bridge != nil {
		t.Fatalf("Release kept an idle host (%v)", err)
	}
}
