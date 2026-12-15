package cli

import (
	"errors"
	"slices"

	"github.com/WendellAdriel/pico/internal/audit"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/policy"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/ui"
)

var abandonedAudits = []string{policy.AuditIgnore, policy.AuditReport, policy.AuditFail}

// runAudit is AuditCommand::execute.
func runAudit(c *Context) error {
	in, io := c.Input, c.IO
	io.Wording = PicoWording
	var facts func() (*platform.Facts, error)
	if format, _ := in.Option("format").(string); format == audit.FormatJSON {
		// JSON key order follows the PHP version, so probe it while the project loads.
		facts = c.platformProbe()
	}
	p, err := c.loadProject("audit", false, facts)
	if err != nil {
		return err
	}
	noDev := in.OptionBool("no-dev")
	if format, _ := in.Option("format").(string); drawsReports(io) && format != audit.FormatJSON && format != audit.FormatPlain {
		source := vendorPath(c, p, "")
		if in.OptionBool("locked") {
			source = ui.LockName()
		}
		io.WriteHeader(ui.Header("pico", "audit", source))
	}
	pkgs, err := p.AuditPackages(in.OptionBool("locked"), noDev)
	if errors.Is(err, project.ErrAuditNeedsLock) {
		return consoleErrorf("%s", err.Error()).titled("audit --locked needs a lock file",
			"Run <pico-name>pico update</pico-name> to create "+ui.Escape(ui.LockName())+", or audit the installed packages without --locked.")
	}
	if err != nil {
		return err
	}
	if len(pkgs) == 0 {
		if needsPackages(p.Root, noDev) {
			if in.OptionBool("locked") {
				io.Notify(ui.Normal, ui.Failure(`No locked packages found but composer.json has requirements. The lock file is likely outdated, run "composer update" to update it.`,
					ui.Escape(ui.LockName())+" has no packages", ui.Escape(ui.ManifestName())+" has requirements, so the lock file is likely out of date.").WithTry("pico update"))
			} else {
				io.Notify(ui.Normal, ui.Failure(`No installed packages found. Please run "composer install" before running "audit" or pass "--locked" to audit the lock file.`,
					"Nothing is installed to audit", "Install the packages first, or audit the lock file with --locked.").WithTry("pico install", "pico audit --locked"))
			}
			return &ExitError{Code: audit.StatusFailed}
		}
		io.Notify(ui.Normal, ui.Note("No packages - skipping audit.", "Nothing to audit", "The project has no packages."))
		return nil
	}
	// Filtered after the empty check, so an empty result is not mistaken for a missing install.
	if in.OptionBool("direct") {
		if pkgs = p.DirectPackages(pkgs, noDev); len(pkgs) == 0 {
			io.Notify(ui.Normal, ui.Note("No direct dependencies - skipping audit.", "Nothing to audit", "The project has no direct dependencies."))
			return nil
		}
	}

	abandoned, hasAbandoned := in.Option("abandoned").(string)
	if hasAbandoned && !slices.Contains(abandonedAudits, abandoned) {
		return consoleErrorf("--abandoned must be one of ignore, report, fail.")
	}
	config, err := p.PolicyConfig(false, false)
	if err != nil {
		return err
	}
	if !config.Enabled {
		io.Notify(ui.Normal, ui.Warning(`<warning>Dependency policies are disabled (via the "policy" config or COMPOSER_POLICY env var), so the audit does not check anything.</warning>`,
			"Dependency policies are off", `The "policy" config or COMPOSER_POLICY turns them off, so the audit checks nothing.`))
	}
	if hasAbandoned {
		config = config.WithAbandonedAudit(abandoned)
	}
	if severities := inputList(in.Option("ignore-severity")); len(severities) > 0 {
		config = config.WithIgnoreSeverity(severities)
	}
	if in.OptionBool("ignore-unreachable") {
		config.IgnoreUnreachable.Audit = true
	}
	format, _ := in.Option("format").(string)
	if !slices.Contains(audit.Formats, format) {
		return consoleErrorf("%s", audit.FormatError("format").Error())
	}

	result, err := p.Audit(pkgs, config, format)
	if err != nil {
		return err
	}
	switch {
	case format == audit.FormatJSON:
		encoded, err := result.JSON()
		if err != nil {
			return err
		}
		io.Write(encoded)
	case drawsReports(io) && format != audit.FormatPlain:
		result.Draw(io, format, false)
	default:
		result.WriteComposer(io, format, false)
	}
	if result.Status != audit.StatusOK {
		return &ExitError{Code: result.Status}
	}
	return nil
}

// needsPackages reports whether the root requires a package that gets installed: platform packages and
// the ones the root provides or replaces never do (cb9047cc2).
func needsPackages(root packages.Interface, noDev bool) bool {
	links := root.Links(packages.Require)
	if !noDev {
		links = append(slices.Clone(links), root.Links(packages.DevRequire)...)
	}
	satisfied := map[string]bool{}
	for _, linkType := range []string{packages.Provide, packages.Replace} {
		for _, link := range root.Links(linkType) {
			satisfied[link.Target] = true
		}
	}
	return slices.ContainsFunc(links, func(link *packages.Link) bool {
		return !satisfied[link.Target] && !packages.IsPlatformPackage(link.Target)
	})
}
