package project

import (
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/install"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/repository"
)

// PathText is a report for one install path.
type PathText struct{ Path, Text string }

// VersionChange is a checkout whose commit moved away from the locked reference.
type VersionChange struct {
	Path                         string
	PreviousVersion, PreviousRef string
	CurrentVersion, CurrentRef   string
}

// StatusReport is what StatusCommand finds in the installed packages, each list in install order.
type StatusReport struct {
	Changes  []PathText
	Unpushed []PathText
	Versions []VersionChange
}

// Empty is whether nothing changed.
func (r *StatusReport) Empty() bool {
	return len(r.Changes) == 0 && len(r.Unpushed) == 0 && len(r.Versions) == 0
}

// setChange is $errors[$path] = $text: a later report for a path replaces the earlier in place.
func (r *StatusReport) setChange(path, text string) {
	if i := slices.IndexFunc(r.Changes, func(c PathText) bool { return c.Path == path }); i >= 0 {
		r.Changes[i].Text = text
		return
	}
	r.Changes = append(r.Changes, PathText{path, text})
}

// Status is StatusCommand::doExecute's scan: local changes, unpushed commits and checkouts on another
// commit than the one installed. debug makes a failed comparison an error.
func (p *Project) Status(debug bool) (*StatusReport, error) {
	installers, err := p.CreateInstallers()
	if err != nil {
		return nil, err
	}
	unlock, err := installers.Store.Shared(p.Ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = unlock() }()
	m := installers.Manager
	pkgs, err := repository.CanonicalPackages(p.Local)
	if err != nil {
		return nil, err
	}
	guesser := packages.Guesser{Environ: p.Environ, Warn: p.warn}
	report := &StatusReport{}
	for _, pkg := range pkgs {
		path, err := m.InstallPath(pkg)
		if err != nil {
			return nil, err
		}
		if path == "" {
			continue
		}
		if install.ReportsChanges(pkg) {
			if isSymlink(path) && !install.IsPathSymlink(pkg, path) {
				report.setChange(path, path+" is a symbolic link.")
			}
			changes, err := m.LocalChanges(pkg, path, debug)
			if err != nil {
				return nil, err
			}
			if changes != "" {
				report.setChange(path, changes)
			}
		}
		if install.VcsCapable(pkg) {
			change, err := p.versionChange(guesser, pkg, path)
			if err != nil {
				return nil, err
			}
			if change != nil {
				report.Versions = append(report.Versions, *change)
			}
		}
		unpushed, err := m.UnpushedChanges(pkg, path)
		if err != nil {
			return nil, err
		}
		if unpushed != "" {
			report.Unpushed = append(report.Unpushed, PathText{path, unpushed})
		}
	}
	return report, nil
}

// versionChange compares the commit the checkout at path is on with the reference it was installed at.
// A path package counts only when path is the root of its own git repository.
func (p *Project) versionChange(guesser packages.Guesser, pkg packages.Interface, path string) (*VersionChange, error) {
	current, err := guesser.Guess(p.Ctx, packages.Dump(pkg), path)
	if err != nil || current == nil || current.Commit == "" {
		return nil, err
	}
	if pkg.Data().DistType != nil && *pkg.Data().DistType == "path" {
		prefix, _, ok := gitutil.New(p.Ctx, p.Environ).Run(p.Ctx, path, "git", "rev-parse", "--show-prefix")
		if !ok || strings.TrimSpace(prefix) != "" {
			return nil, nil
		}
	}
	data := pkg.Data()
	var previous *string
	switch deref(data.InstallationSource) {
	case "source":
		previous = data.SourceReference
	case "dist":
		previous = data.DistReference
	}
	ref := deref(previous)
	if ref == "" || ref == "0" || current.Commit == ref || current.PrettyVersion == ref {
		return nil, nil
	}
	return &VersionChange{Path: path, PreviousVersion: pkg.PrettyVersion(), PreviousRef: ref, CurrentVersion: current.PrettyVersion, CurrentRef: current.Commit}, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func isSymlink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&fs.ModeSymlink != 0
}
