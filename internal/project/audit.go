package project

import (
	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/policy"
)

// PolicyConfig is createPolicyConfig for a command without blocking options.
func (p *Project) PolicyConfig(noBlocking, noCooldown bool) (policy.Config, error) {
	env := composerconfig.Env(p.Getenv)
	if env == nil {
		env = func(string) (string, bool) { return "", false }
	}
	return policy.ForCommand(p.Config, env, noBlocking, noCooldown)
}
