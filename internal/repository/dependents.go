package repository

import (
	"slices"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/version"
)

// DoesNotRequire is Link::TYPE_DOES_NOT_REQUIRE, the link why-not adds for a root that lacks a requirement.
const DoesNotRequire = "does not require"

// Dependent is one result of GetDependents: a package, its link to the needle and its own dependents.
// Stopped is Composer's false children, which the tree prints as a circular dependency.
type Dependent struct {
	Package  packages.Interface
	Link     *packages.Link
	Children []Dependent
	Stopped  bool
}

// GetDependents is InstalledRepository::getDependents: the packages that require, replace or conflict with
// the needles. With invert, it lists what prevents a version that constraint matches from installing.
func (r *Installed) GetDependents(needles []string, constraint version.Constraint, invert, recurse bool) ([]Dependent, error) {
	return r.dependents(lowerAll(needles), constraint, invert, recurse, nil)
}

func (r *Installed) dependents(needles []string, constraint version.Constraint, invert, recurse bool, found []string) ([]Dependent, error) {
	if found == nil {
		found = slices.Clone(needles)
	}
	all, err := r.Packages()
	if err != nil {
		return nil, err
	}
	var root packages.Interface
	for _, pkg := range all {
		if isRootPackage(pkg) {
			root = pkg
			break
		}
	}

	var results []Dependent
	// nested recurses from a dependent, unless it is already in this branch of the tree, and reports
	// whether it did.
	nested := func(pkg packages.Interface, link *packages.Link, name string, inTree *[]string) (bool, error) {
		if slices.Contains(*inTree, name) {
			results = append(results, Dependent{Package: pkg, Link: link, Stopped: true})
			return false, nil
		}
		*inTree = append(*inTree, name)
		var children []Dependent
		if recurse {
			var err error
			if children, err = r.dependents([]string{name}, nil, false, true, *inTree); err != nil {
				return false, err
			}
		}
		results = append(results, Dependent{Package: pkg, Link: link, Children: children})
		return true, nil
	}

	for _, pkg := range all {
		links := slices.Clone(pkg.Links(packages.Require))
		inTree := slices.Clone(found)
		if !invert {
			links = union(links, pkg.Links(packages.Replace))
			// A package replacing the needle stands in for it, so what depends on it counts too.
			for _, link := range pkg.Links(packages.Replace) {
				for _, needle := range slices.Clone(needles) {
					if link.Source != needle || (constraint != nil && !link.Constraint.Matches(constraint)) {
						continue
					}
					followed, err := nested(pkg, link, link.Target, &inTree)
					if err != nil {
						return nil, err
					}
					if followed {
						needles = append(needles, link.Target)
					}
				}
			}
		}
		if isRootPackage(pkg) {
			links = union(links, pkg.Links(packages.DevRequire))
		}
		for _, link := range links {
			for _, needle := range needles {
				if link.Target != needle || (constraint != nil && link.Constraint.Matches(constraint) == invert) {
					continue
				}
				if _, err := nested(pkg, link, link.Source, &inTree); err != nil {
					return nil, err
				}
			}
		}

		conflicts, err := r.conflicting(pkg, needles, invert)
		if err != nil {
			return nil, err
		}
		results = append(results, conflicts...)

		if invert && constraint != nil && slices.Contains(needles, pkg.Name()) && constraint.Matches(version.NewSingle(version.OpEQ, pkg.Version())) {
			blocking, err := r.unsatisfiedRequires(pkg, root, all)
			if err != nil {
				return nil, err
			}
			results = append(results, blocking...)
		}
	}
	return results, nil
}

// conflicting is the conflict part of getDependents: with invert, the needle's own conflicts with an
// installed version, then every package's conflict with an installed needle.
func (r *Installed) conflicting(pkg packages.Interface, needles []string, invert bool) ([]Dependent, error) {
	var results []Dependent
	check := func(link *packages.Link) error {
		found, err := r.FindPackages(link.Target, nil)
		if err != nil {
			return err
		}
		for _, other := range found {
			if link.Constraint.Matches(version.NewSingle(version.OpEQ, other.Version())) == invert {
				results = append(results, Dependent{Package: pkg, Link: link, Stopped: true})
			}
		}
		return nil
	}
	if invert && slices.Contains(needles, pkg.Name()) {
		for _, link := range pkg.Links(packages.Conflict) {
			if err := check(link); err != nil {
				return nil, err
			}
		}
	}
	for _, link := range pkg.Links(packages.Conflict) {
		if slices.Contains(needles, link.Target) {
			if err := check(link); err != nil {
				return nil, err
			}
		}
	}
	return results, nil
}

// unsatisfiedRequires is why-not's last check on the version asked about: its requirements that the
// installed packages or the platform do not meet, and the root requirement that pins them.
func (r *Installed) unsatisfiedRequires(pkg, root packages.Interface, all []packages.Interface) ([]Dependent, error) {
	var results []Dependent
requires:
	for _, link := range pkg.Links(packages.Require) {
		if packages.IsPlatformPackage(link.Target) {
			match, err := r.FindPackage(link.Target, link.Constraint)
			if err != nil {
				return nil, err
			}
			if match != nil {
				continue
			}
			platform, err := r.FindPackage(link.Target, nil)
			if err != nil {
				return nil, err
			}
			description := "but it is missing"
			if platform != nil {
				description = "but " + platform.PrettyVersion() + " is installed"
			}
			missing := packages.NewLink(pkg.Name(), link.Target, &version.MatchAll{}, packages.Require, link.PrettyConstraint+" "+description)
			results = append(results, Dependent{Package: pkg, Link: missing, Stopped: true})
			continue
		}

		for _, other := range all {
			if !slices.Contains(other.Names(true), link.Target) {
				continue
			}
			var installed version.Constraint = version.NewSingle(version.OpEQ, other.Version())
			if link.Target != other.Name() {
				for _, prov := range append(other.Links(packages.Replace), other.Links(packages.Provide)...) {
					if prov.Target == link.Target {
						installed = prov.Constraint
						break
					}
				}
			}
			if link.Constraint.Matches(installed) {
				continue requires
			}
			if root == nil {
				results = append(results, Dependent{Package: pkg, Link: link, Stopped: true})
				continue requires
			}
			for _, rootReq := range append(root.Links(packages.Require), root.Links(packages.DevRequire)...) {
				if slices.Contains(other.Names(true), rootReq.Target) && !rootReq.Constraint.Matches(link.Constraint) {
					results = append(results, Dependent{Package: pkg, Link: link, Stopped: true}, Dependent{Package: root, Link: rootReq, Stopped: true})
					continue requires
				}
			}
			notRequired := packages.NewLink(root.Name(), link.Target, &version.MatchAll{}, DoesNotRequire, "but "+other.PrettyVersion()+" is installed")
			results = append(results, Dependent{Package: pkg, Link: link, Stopped: true}, Dependent{Package: root, Link: notRequired, Stopped: true})
			continue requires
		}
	}
	return results, nil
}

// union is PHP's array + on links keyed by target: extra adds only the targets links lacks.
func union(links, extra packages.Links) packages.Links {
	for _, link := range extra {
		if !slices.ContainsFunc(links, func(existing *packages.Link) bool { return existing.Target == link.Target }) {
			links = append(links, link)
		}
	}
	return links
}

func isRootPackage(pkg packages.Interface) bool {
	return pkg.Data().Kind == packages.KindRoot
}

func lowerAll(names []string) []string {
	lowered := make([]string, len(names))
	for i, name := range names {
		lowered[i] = phpjson.Lower(name)
	}
	return lowered
}
