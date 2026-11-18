package cli

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/ui"
)

func TestDrawPlatformResultsShowsEachRequirementWithItsStatus(t *testing.T) {
	var out strings.Builder
	io := &ui.IO{Out: &out, OutDecorated: true, Verbosity: ui.Normal}
	drawPlatformResults(io, []project.PlatformResult{
		{Name: "ext-json", Version: "8.3.4", Status: "success"},
		{Name: "ext-intl", Version: "n/a", Status: "missing", Link: &packages.Link{Source: "__root__", Description: "requires", Target: "ext-intl", PrettyConstraint: "*"}},
		{Name: "php", Version: "8.3.4", Status: "failed", Link: &packages.Link{Source: "acme/lib", Description: "requires", Target: "php", PrettyConstraint: ">=9"}},
	})
	want := `
 Platform  1 met · 2 failed
  ✓ ext-json  8.3.4
  ✗ ext-intl  missing  composer.json requires ext-intl *
  ✗ php       8.3.4    acme/lib requires php >=9
`
	if got := ansi.Strip(out.String()); got != want {
		t.Errorf("table:\n%s\nwant:\n%s", got, want)
	}
}
