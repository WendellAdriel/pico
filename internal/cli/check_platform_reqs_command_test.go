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
	ui.SetProjectFiles(ui.ProjectFiles{Manifest: "composer.json", Lock: "composer.lock"})
	var out strings.Builder
	io := &ui.IO{Out: &out, Err: &out, OutDecorated: true, Verbosity: ui.Normal}
	drawPlatformResults(&Context{IO: io, App: &App{width: 80}}, []project.PlatformResult{
		{Name: "ext-json", Version: "8.3.4", Status: "success"},
		{Name: "ext-intl", Version: "n/a", Status: "missing", Link: &packages.Link{Source: "__root__", Description: "requires", Target: "ext-intl", PrettyConstraint: "*"}},
		{Name: "php", Version: "8.3.4", Status: "failed", Link: &packages.Link{Source: "acme/lib", Description: "requires", Target: "php", PrettyConstraint: ">=9"}},
	}, "vendor/")
	want := `
  pico  check-platform-reqs  vendor/

  ╭─ Platform ────────────────────────────────────╮
  │ ✓  ext-json  8.3.4                            │
  │ ✗  ext-intl  missing  needs * · composer.json │
  │ ✗  php       8.3.4    needs >=9 · acme/lib    │
  ╰───────────────────────────────────────────────╯

  1 met  ·  2 not met

  ╭─ ✗ 2 requirements not met ────────────────────────────────────────────────╮
  │ Install or enable ext-intl, php for the PHP that runs this project, or    │
  │ skip the check for one install.                                           │
  │                                                                           │
  │ Try                                                                       │
  │ › pico install --ignore-platform-req=ext-intl                             │
  ╰───────────────────────────────────────────────────────────────────────────╯

`
	if got := ansi.Strip(out.String()); got != want {
		t.Errorf("table:\n%s\nwant:\n%s", got, want)
	}
}
