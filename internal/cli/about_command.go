package cli

import (
	"github.com/WendellAdriel/pico/internal/banner"
	"github.com/WendellAdriel/pico/internal/release"
	"github.com/WendellAdriel/pico/internal/ui"
)

// runAbout is AboutCommand::execute about Pico: its name and version, what it is and where to read more.
// A color terminal gets the banner and a panel with the version, the Composer release Pico targets, the
// docs and the source.
func runAbout(c *Context) error {
	io, app := c.IO, c.App
	if drawsReports(io) {
		shown := commandBanner(c)
		view := newReportView(c)
		if !shown {
			view = startReport(c, "about", "")
		}
		rows := []reportRow{{cells: []string{"<pico-muted>Version</pico-muted>", "<pico-name>" + ui.Escape(app.version) + "</pico-name>"}}}
		if app.date != "" {
			rows = append(rows, reportRow{cells: []string{"<pico-muted>Built</pico-muted>", ui.Escape(app.date)}})
		}
		source := "https://github.com/" + release.Repository
		rows = append(rows,
			reportRow{cells: []string{"<pico-muted>Targets</pico-muted>", "Composer " + release.ComposerVersion}},
			reportRow{cells: []string{"<pico-muted>Docs</pico-muted>", "<href=https://" + banner.Site + "><pico-accent>https://" + banner.Site + "</pico-accent></>"}},
			reportRow{cells: []string{"<pico-muted>Source</pico-muted>", "<href=" + source + "><pico-accent>" + source + "</pico-accent></>"}},
			reportRow{cells: []string{"<pico-muted>What</pico-muted>", "Installs and updates the dependencies of PHP projects and libraries, reading and writing composer.json, the lock file and vendor/."}, wrap: true},
		)
		view.section(app.name, rows)
		if !shown {
			view.addSummary("<pico-muted>" + banner.Tagline + "</pico-muted>")
		}
		view.flush()
		return nil
	}
	io.Write("<info>" + app.name + " - " + tagline + " - version " + ui.Escape(app.version) + "</info>\n" +
		"<comment>" + app.name + " installs and updates the dependencies of PHP projects and libraries, reading and writing composer.json, composer.lock and vendor/.\n" +
		"See https://github.com/" + release.Repository + " for more information.</comment>")
	return nil
}
