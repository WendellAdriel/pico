package project

import (
	"errors"
	"slices"

	"github.com/WendellAdriel/pico/internal/audit"
	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/filterlist"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/policy"
	"github.com/WendellAdriel/pico/internal/repository"
)

// ErrAuditNeedsLock is the audit --locked error for a project without a lock file.
var ErrAuditNeedsLock = errors.New("Valid composer.json and composer.lock files are required to run this command with --locked")

// AuditPackages is AuditCommand::getPackages: the locked packages with locked, or else the installed
// ones, without those only require-dev needs when noDev.
func (p *Project) AuditPackages(locked, noDev bool) ([]packages.Interface, error) {
	if locked {
		if !p.IsLocked() {
			return nil, ErrAuditNeedsLock
		}
		locker, err := p.readLocker()
		if err != nil {
			return nil, err
		}
		repo, err := locker.LockedRepository(!noDev)
		if err != nil {
			return nil, err
		}
		return repo.Packages()
	}
	installed, err := p.Local.Packages()
	if err != nil {
		return nil, err
	}
	if noDev {
		return repository.FilterRequiredPackages(installed, p.Root, false), nil
	}
	return installed, nil
}

// DirectPackages is filterDirectPackages: the packages the root requires, by any of their names.
func (p *Project) DirectPackages(pkgs []packages.Interface, noDev bool) []packages.Interface {
	requires := p.Root.Links(packages.Require)
	if !noDev {
		requires = append(requires, p.Root.Links(packages.DevRequire)...)
	}
	var direct []packages.Interface
	for _, pkg := range pkgs {
		names := pkg.Names(true)
		if slices.ContainsFunc(requires, func(l *packages.Link) bool { return slices.Contains(names, l.Target) }) {
			direct = append(direct, pkg)
		}
	}
	return direct
}

// PolicyConfig is createPolicyConfig for a command without blocking options.
func (p *Project) PolicyConfig(noBlocking, noCooldown bool) (policy.Config, error) {
	env := composerconfig.Env(p.Getenv)
	if env == nil {
		env = func(string) (string, bool) { return "", false }
	}
	return policy.ForCommand(p.Config, env, noBlocking, noCooldown)
}

// Audit runs the audit of pkgs against the project's repositories.
func (p *Project) Audit(pkgs []packages.Interface, config policy.Config, format string) (*audit.Result, error) {
	repos := p.Repos.Repositories()
	repositories := make([]any, len(repos))
	for i, repo := range repos {
		repositories[i] = repo
	}
	in := audit.Input{Config: config, Repositories: repositories, Packages: pkgs, Format: format}
	if config.Enabled {
		set, err := filterlist.NewProviderSet(p.Ctx, config, repositories, p.HTTP)
		if err != nil {
			return nil, err
		}
		in.FilterLists = set
	}
	// Composer's JSON follows the PHP it runs on, which here is the PHP that runs scripts. The probe runs
	// while the audit does, so its cache check adds no time.
	probed := make(chan *platform.Facts, 1)
	if format == audit.FormatJSON {
		go func() {
			facts, _ := p.platformFacts()
			probed <- facts
		}()
	}
	result, err := audit.Run(in)
	if err != nil || format != audit.FormatJSON {
		return result, err
	}
	if facts := <-probed; facts != nil && facts.PHPVersionID > 0 {
		result.SubclassFirst = facts.PHPVersionID < 80100
	}
	return result, nil
}

// DrawHeldAudit draws the audit report a run with HoldAudit kept, if any.
func (p *Project) DrawHeldAudit() {
	if p.heldAudit != nil {
		p.heldAudit()
		p.heldAudit = nil
	}
}

// writeAudit prints an install or update audit, where failing advisories only warn. With hold, a drawn
// report waits for DrawHeldAudit.
func (p *Project) writeAudit(result *audit.Result, format string, hold bool) error {
	switch {
	case format == audit.FormatJSON:
		encoded, err := result.JSON()
		if err != nil {
			return err
		}
		p.IO.Write(encoded)
	case p.IO.DrawsReports() && format != audit.FormatPlain && hold:
		p.heldAudit = func() { result.Draw(p.IO, format, true) }
	case p.IO.DrawsReports() && format != audit.FormatPlain:
		result.Draw(p.IO, format, true)
	default:
		result.WriteComposer(p.IO, format, true)
	}
	return nil
}
