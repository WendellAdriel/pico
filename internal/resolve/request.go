package resolve

import (
	"fmt"
	"regexp"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/version"
)

// How a partial update treats the dependencies of the packages it lists, as Request::UPDATE_*.
const (
	UpdateOnlyListed                            = 0
	UpdateListedWithTransitiveDepsNoRootRequire = 1
	UpdateListedWithTransitiveDeps              = 2
)

// Requirement is a package name and the constraint required of it.
type Requirement struct {
	Name       string
	Constraint version.Constraint
}

// Request is what the solver must satisfy: required names, fixed packages that must stay, and locked
// packages that stay unless an update unlocks them.
type Request struct {
	lockedRepository *repository.Lock
	requires         orderedMap[version.Constraint]
	fixed            packageSet
	locked           packageSet
	fixedLocked      packageSet
	updateAllowList  []string
	updateAllowRegex *regexp.Regexp
	transitive       int
	restricted       []string
	isRestricted     bool
}

// NewRequest starts a request; lockedRepository is the lock file's packages, or nil.
func NewRequest(lockedRepository *repository.Lock) *Request {
	return &Request{lockedRepository: lockedRepository}
}

// RequireName requires a package name; a nil constraint accepts any version.
func (r *Request) RequireName(name string, constraint version.Constraint) error {
	name = asciiLower(name)
	if constraint == nil {
		constraint = &version.MatchAll{}
	}
	if existing, ok := r.requires.get(name); ok {
		return fmt.Errorf("Overwriting requires seems like a bug (%s %s => %s, check why it is happening, might be a root alias", name, existing.PrettyString(), constraint.PrettyString())
	}
	r.requires.set(name, constraint)
	return nil
}

// FixPackage keeps a package installed as it is.
func (r *Request) FixPackage(pkg packages.Interface) { r.fixed.add(pkg) }

// LockPackage keeps a package at its locked version unless the update unlocks it.
func (r *Request) LockPackage(pkg packages.Interface) { r.locked.add(pkg) }

// FixLockedPackage marks a locked package that must not change.
func (r *Request) FixLockedPackage(pkg packages.Interface) {
	r.fixed.add(pkg)
	r.fixedLocked.add(pkg)
}

// UnlockPackage lets a locked package change again.
func (r *Request) UnlockPackage(pkg packages.Interface) { r.locked.remove(pkg) }

// SetUpdateAllowList limits the update to the named packages (with "*" wildcards) and, depending on
// transitive, their dependencies.
func (r *Request) SetUpdateAllowList(allowList []string, transitive int) {
	r.updateAllowList = allowList
	r.updateAllowRegex = nil
	if len(allowList) > 0 {
		r.updateAllowRegex = packages.NamesToRegexp(allowList)
	}
	r.transitive = transitive
}

// IsInUpdateAllowList reports whether a package name may update in a partial update.
func (r *Request) IsInUpdateAllowList(name string) bool {
	return r.updateAllowRegex != nil && r.updateAllowRegex.MatchString(name)
}

// UpdateAllowList returns the patterns of a partial update.
func (r *Request) UpdateAllowList() []string { return r.updateAllowList }

// UpdateAllowTransitiveDependencies reports -w or -W.
func (r *Request) UpdateAllowTransitiveDependencies() bool { return r.transitive != UpdateOnlyListed }

// UpdateAllowTransitiveRootDependencies reports -W.
func (r *Request) UpdateAllowTransitiveRootDependencies() bool {
	return r.transitive == UpdateListedWithTransitiveDeps
}

// Requires lists the required names in the order they were added.
func (r *Request) Requires() []Requirement {
	keys := r.requires.keyList()
	requires := make([]Requirement, len(keys))
	for i, name := range keys {
		constraint, _ := r.requires.get(name)
		requires[i] = Requirement{name, constraint}
	}
	return requires
}

// Require returns the constraint a name is required with.
func (r *Request) Require(name string) (version.Constraint, bool) { return r.requires.get(name) }

// FixedPackages lists the fixed packages.
func (r *Request) FixedPackages() []packages.Interface { return r.fixed.list }

// IsFixedPackage reports a fixed package.
func (r *Request) IsFixedPackage(pkg packages.Interface) bool { return r.fixed.has(pkg) }

// LockedPackages is getLockedPackages: the locked packages, then the fixed locked ones.
func (r *Request) LockedPackages() []packages.Interface {
	return concat(r.locked.list, r.fixedLocked.list)
}

// IsLockedPackage reports a locked or fixed locked package.
func (r *Request) IsLockedPackage(pkg packages.Interface) bool {
	return r.locked.has(pkg) || r.fixedLocked.has(pkg)
}

// FixedOrLockedPackages is getFixedOrLockedPackages: the fixed packages, then the locked ones.
func (r *Request) FixedOrLockedPackages() []packages.Interface {
	return concat(r.fixed.list, r.locked.list)
}

// PresentMap lists the packages present before the update: the lock file's, then the fixed ones.
func (r *Request) PresentMap() []packages.Interface {
	var present packageSet
	if r.lockedRepository != nil {
		pkgs, _ := r.lockedRepository.Packages()
		for _, pkg := range pkgs {
			present.add(pkg)
		}
	}
	for _, pkg := range r.fixed.list {
		present.add(pkg)
	}
	return present.list
}

// LockedRepository is the lock file's repository, or nil.
func (r *Request) LockedRepository() *repository.Lock { return r.lockedRepository }

// RestrictPackages limits which names the pool builder loads.
func (r *Request) RestrictPackages(names []string) {
	r.restricted = names
	r.isRestricted = true
}

// RestrictedPackages returns the names set by RestrictPackages, and whether any were.
func (r *Request) RestrictedPackages() ([]string, bool) { return r.restricted, r.isRestricted }

func concat(a, b []packages.Interface) []packages.Interface {
	out := make([]packages.Interface, 0, len(a)+len(b))
	return append(append(out, a...), b...)
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}
