package project

import (
	"slices"
	"sort"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// PlatformResult is one row of check-platform-reqs.
type PlatformResult struct {
	Name, Version string
	// Link is the requirement that failed, or nil.
	Link *packages.Link
	// Status is "success", "failed" or "missing".
	Status string
	// Provider names the package that provides or replaces Name, or is empty.
	Provider string
}

// CheckPlatformReqs is CheckPlatformReqsCommand::execute up to the table: the platform requirements of the
// installed packages, or the locked ones with lockOnly or without a vendor folder, checked against the
// real platform without config.platform. It returns the exit code: 2 when a requirement is missing, 1
// when one fails. A drawn report names its source in the header, so the source line is left out.
func (p *Project) CheckPlatformReqs(lockOnly, noDev, drawn bool) ([]PlatformResult, int, error) {
	which := ""
	if noDev {
		which = "non-dev "
	}
	var source repository.Repository
	var removed []string
	installed, err := p.Local.Packages()
	if err != nil {
		return nil, 0, err
	}
	switch {
	case lockOnly:
		if !drawn {
			p.IO.WriteError("<info>Checking " + which + "platform requirements using the lock file</info>")
		}
	case len(installed) == 0:
		p.IO.Notify(ui.Normal, ui.Note("<warning>No vendor dir present, checking "+which+"platform requirements from the lock file</warning>",
			"Checking the lock file", "Nothing is installed yet, so Pico checks the requirements in the lock file."))
	default:
		if noDev {
			removed = p.Local.DevPackageNames
		}
		if !drawn {
			p.IO.WriteError("<info>Checking " + which + "platform requirements for packages in the vendor dir</info>")
		}
		source = p.Local
	}
	if source == nil {
		locker, err := p.readLocker()
		if err != nil {
			return nil, 0, err
		}
		if source, err = locker.LockedRepository(!noDev); err != nil {
			return nil, 0, err
		}
	}

	requires := map[string][]*packages.Link{}
	if !noDev {
		for _, link := range p.Root.Links(packages.DevRequire) {
			requires[link.Target] = []*packages.Link{link}
		}
	}
	rootRepo, err := repository.NewRootPackage(packages.Clone(p.Root))
	if err != nil {
		return nil, 0, err
	}
	repo, err := repository.NewInstalled(source, rootRepo)
	if err != nil {
		return nil, 0, err
	}
	all, err := repo.Packages()
	if err != nil {
		return nil, 0, err
	}
	for _, pkg := range all {
		if slices.Contains(removed, pkg.Name()) {
			continue
		}
		for _, link := range pkg.Links(packages.Require) {
			requires[link.Target] = append(requires[link.Target], link)
		}
	}
	facts, err := p.platformFacts()
	if err != nil {
		return nil, 0, err
	}
	real, err := platform.New(facts, nil)
	if err != nil {
		return nil, 0, err
	}
	platformRepo, err := repository.NewPlatform(real)
	if err != nil {
		return nil, 0, err
	}
	if err := repo.AddRepository(platformRepo); err != nil {
		return nil, 0, err
	}

	names := make([]string, 0, len(requires))
	for name := range requires {
		names = append(names, name)
	}
	sort.Strings(names)
	var results []PlatformResult
	exitCode := 0
	for _, name := range names {
		if !packages.IsPlatformPackage(name) {
			continue
		}
		candidates, err := repo.FindPackagesWithReplacersAndProviders(name, nil)
		if err != nil {
			return nil, 0, err
		}
		if len(candidates) == 0 {
			results = append(results, PlatformResult{Name: name, Version: "n/a", Link: requires[name][0], Status: "missing"})
			exitCode = 2
			continue
		}
		result, failures := checkCandidates(name, candidates, requires[name])
		if result != nil {
			results = append(results, *result)
			continue
		}
		results = append(results, failures...)
		exitCode = max(exitCode, 1)
	}
	return results, exitCode, nil
}

// checkCandidates returns the first candidate that meets every link, or else the first failure of each.
func checkCandidates(name string, candidates []packages.Interface, links []*packages.Link) (*PlatformResult, []PlatformResult) {
	var failures []PlatformResult
	for _, candidate := range candidates {
		row := PlatformResult{Name: name}
		var provided version.Constraint
		if candidate.Name() == name {
			row.Name = candidate.PrettyName()
			single := version.NewSingle(version.OpEQ, candidate.Version())
			single.SetPrettyString(candidate.PrettyVersion())
			provided = single
		} else {
			row.Provider = candidate.PrettyName()
			for _, link := range append(candidate.Links(packages.Provide), candidate.Links(packages.Replace)...) {
				if link.Target == name {
					provided = link.Constraint
					break
				}
			}
		}
		if provided == nil {
			continue
		}
		row.Version = provided.PrettyString()
		if i := slices.IndexFunc(links, func(link *packages.Link) bool { return !link.Constraint.Matches(provided) }); i >= 0 {
			row.Link, row.Status = links[i], "failed"
			failures = append(failures, row)
			continue
		}
		row.Status = "success"
		return &row, nil
	}
	return nil, failures
}
