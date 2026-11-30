package script

import (
	"slices"
	"testing"
)

func TestHostTurnsXdebugOffUnlessComposerAllowsIt(t *testing.T) {
	cases := []struct {
		name      string
		environ   []string
		wantIni   []string
		wantAdded []string
	}{
		{"default", []string{"PATH=/bin"}, []string{"xdebug.mode=off"}, nil},
		{"XDEBUG_MODE set", []string{"XDEBUG_MODE=debug"}, []string{"xdebug.mode=off"}, []string{"XDEBUG_MODE=off", "PICO_XDEBUG_MODE=debug"}},
		{"allowed", []string{"COMPOSER_ALLOW_XDEBUG=1", "XDEBUG_MODE=debug"}, nil, nil},
		{"allowed with restart settings", []string{"COMPOSER_ALLOW_XDEBUG=1|x"}, nil, nil},
		{"zero does not allow", []string{"COMPOSER_ALLOW_XDEBUG=0"}, []string{"xdebug.mode=off"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := NewEnvironment(c.environ)
			environ, ini := withoutXdebug(env)
			if !slices.Equal(ini, c.wantIni) {
				t.Errorf("ini = %v, want %v", ini, c.wantIni)
			}
			if added := environ[len(env.List()):]; !slices.Equal(added, c.wantAdded) {
				t.Errorf("added environment = %v, want %v", added, c.wantAdded)
			}
		})
	}
}
