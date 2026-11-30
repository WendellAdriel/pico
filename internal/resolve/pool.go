package resolve

import (
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/version"
)

// Pool holds the packages the solver may choose from. Each package's ID is its position, from 1, and
// is the literal rules use for it.
type Pool struct {
	packages      []packages.Interface
	byName        map[string][]packages.Interface
	providerCache map[string]map[string][]packages.Interface
	unacceptable  []packages.Interface
	// removedVersions are the versions the pool optimizer dropped, by name, for problem reports.
	removedVersions          map[string]*versionMap
	removedVersionsByPackage map[packages.Interface]*versionMap
	// policyRemoved are the versions the advisory, filter list and cooldown policies dropped.
	policyRemoved *policyRemovals
}

// NewPool numbers the packages and indexes them by every name they have, provided ones included.
func NewPool(pkgs []packages.Interface, unacceptable []packages.Interface) *Pool {
	return newPool(pkgs, unacceptable, nil, nil)
}

func newPool(pkgs, unacceptable []packages.Interface, removed map[string]*versionMap, removedByPackage map[packages.Interface]*versionMap) *Pool {
	p := &Pool{
		packages:                 make([]packages.Interface, 0, len(pkgs)),
		byName:                   map[string][]packages.Interface{},
		providerCache:            map[string]map[string][]packages.Interface{},
		unacceptable:             unacceptable,
		removedVersions:          removed,
		removedVersionsByPackage: removedByPackage,
	}
	for i, pkg := range pkgs {
		p.packages = append(p.packages, pkg)
		pkg.SetID(i + 1)
		for _, name := range pkg.Names(true) {
			p.byName[name] = append(p.byName[name], pkg)
		}
	}
	return p
}

// Packages lists the pool's packages in ID order.
func (p *Pool) Packages() []packages.Interface { return p.packages }

// Count is the number of packages.
func (p *Pool) Count() int { return len(p.packages) }

// PackageByID returns the package with an ID.
func (p *Pool) PackageByID(id int) packages.Interface { return p.packages[id-1] }

// LiteralToPackage returns the package a rule literal refers to.
func (p *Pool) LiteralToPackage(literal int) packages.Interface {
	if literal < 0 {
		literal = -literal
	}
	return p.PackageByID(literal)
}

// LiteralToPrettyString describes a literal as install, keep, remove or "don't install".
func (p *Pool) LiteralToPrettyString(literal int, installed map[int]bool) string {
	pkg := p.LiteralToPackage(literal)
	var prefix string
	switch {
	case installed[pkg.ID()] && literal > 0:
		prefix = "keep"
	case installed[pkg.ID()]:
		prefix = "remove"
	case literal > 0:
		prefix = "install"
	default:
		prefix = "don't install"
	}
	return prefix + " " + packages.PrettyString(pkg)
}

// WhatProvides returns the packages named, providing or replacing name that match constraint, which
// may be nil to accept any version.
func (p *Pool) WhatProvides(name string, constraint version.Constraint) []packages.Interface {
	key := ""
	if constraint != nil {
		key = constraint.String()
	}
	byConstraint := p.providerCache[name]
	if matches, ok := byConstraint[key]; ok {
		return matches
	}
	if byConstraint == nil {
		byConstraint = map[string][]packages.Interface{}
		p.providerCache[name] = byConstraint
	}
	var matches []packages.Interface
	for _, candidate := range p.byName[name] {
		if p.Match(candidate, name, constraint) {
			matches = append(matches, candidate)
		}
	}
	byConstraint[key] = matches
	return matches
}

// Match reports whether candidate has, provides or replaces name in a version the constraint accepts.
func (p *Pool) Match(candidate packages.Interface, name string, constraint version.Constraint) bool {
	if candidate.Name() == name {
		return constraint == nil || version.Match(constraint, version.OpEQ, candidate.Version())
	}
	for _, linkType := range []string{packages.Provide, packages.Replace} {
		for _, link := range candidate.Links(linkType) {
			if link.Target == name && (constraint == nil || constraint.Matches(link.Constraint)) {
				return true
			}
		}
	}
	return false
}

// IsUnacceptableFixedOrLockedPackage reports a fixed or locked package the stability rules rejected.
func (p *Pool) IsUnacceptableFixedOrLockedPackage(pkg packages.Interface) bool {
	for _, unacceptable := range p.unacceptable {
		if unacceptable == pkg {
			return true
		}
	}
	return false
}

// UnacceptableFixedOrLockedPackages lists the fixed or locked packages the stability rules rejected.
func (p *Pool) UnacceptableFixedOrLockedPackages() []packages.Interface { return p.unacceptable }

// RemovedVersions returns the versions of name the optimizer removed that the constraint accepts.
func (p *Pool) RemovedVersions(name string, constraint version.Constraint) *versionMap {
	result := &versionMap{}
	removed := p.removedVersions[name]
	if removed == nil {
		return result
	}
	for _, v := range removed.keyList() {
		if constraint.Matches(version.NewSingle(version.OpEQ, v)) {
			pretty, _ := removed.get(v)
			result.set(v, pretty)
		}
	}
	return result
}

// RemovedVersionsByPackage returns the versions the optimizer removed in favor of pkg.
func (p *Pool) RemovedVersionsByPackage(pkg packages.Interface) *versionMap {
	if removed := p.removedVersionsByPackage[pkg]; removed != nil {
		return removed
	}
	return &versionMap{}
}

func (p *Pool) String() string {
	var b strings.Builder
	b.WriteString("Pool:\n")
	for _, pkg := range p.packages {
		id := strconv.Itoa(pkg.ID())
		b.WriteString("- " + strings.Repeat(" ", max(0, 6-len(id))) + id + ": " + pkg.Name() + "\n")
	}
	return b.String()
}
