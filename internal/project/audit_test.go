package project

import (
	"context"
	"testing"

	"github.com/WendellAdriel/pico/internal/audit"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/policy"
	"github.com/WendellAdriel/pico/internal/repository"
)

// An audit's JSON keys follow the PHP that runs scripts, as Composer's follow the PHP it runs on: PHP
// before 8.1, 8.0 included, writes a subclass's own properties first.
func TestAuditJSONFollowsTheProbedPHP(t *testing.T) {
	for _, c := range []struct {
		id     int64
		format string
		want   bool
	}{
		{80000, audit.FormatJSON, true},
		{80100, audit.FormatJSON, false},
		{70400, "table", false},
	} {
		p := &Project{Ctx: context.Background(), Repos: &repository.Manager{},
			PlatformFacts: func() (*platform.Facts, error) { return &platform.Facts{PHPVersionID: c.id}, nil }}
		result, err := p.Audit(nil, policy.Config{}, c.format)
		if err != nil {
			t.Fatal(err)
		}
		if result.SubclassFirst != c.want {
			t.Errorf("PHP %d, %s: SubclassFirst %v, want %v", c.id, c.format, result.SubclassFirst, c.want)
		}
	}
}
