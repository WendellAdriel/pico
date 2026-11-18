package resolve

import (
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
)

// LockTransaction is the solver's result: the operations from the lock file's packages to the solved
// ones, and the packages the new lock file lists.
type LockTransaction struct {
	*Transaction
	present    map[packages.Interface]bool
	presentMap []packages.Interface
	unlockable map[int]bool
	all        []packages.Interface
	nonDev     []packages.Interface
	dev        []packages.Interface
}

func newLockTransaction(pool *Pool, present, fixed []packages.Interface, decisions *Decisions) (*LockTransaction, error) {
	t := &LockTransaction{present: map[packages.Interface]bool{}, presentMap: present, unlockable: map[int]bool{}}
	for _, pkg := range present {
		t.present[pkg] = true
	}
	for _, pkg := range fixed {
		t.unlockable[pkg.ID()] = true
	}
	// Composer iterates the decisions from the last one back.
	for i := decisions.Len() - 1; i >= 0; i-- {
		literal := decisions.atOffset(i).Literal
		if literal <= 0 {
			continue
		}
		pkg := pool.LiteralToPackage(literal)
		t.all = append(t.all, pkg)
		if !t.unlockable[pkg.ID()] {
			t.nonDev = append(t.nonDev, pkg)
		}
	}
	transaction, err := NewTransaction(present, t.all)
	if err != nil {
		return nil, err
	}
	t.Transaction = transaction
	return t, nil
}

// SetNonDevPackages splits the result in dev and non-dev packages, the non-dev ones being those a
// solve without dev requirements kept.
func (t *LockTransaction) SetNonDevPackages(extraction *LockTransaction) {
	t.dev = t.nonDev
	t.nonDev = nil
	kept := make([]bool, len(t.dev))
	for _, pkg := range extraction.NewLockPackages(false, false) {
		for i, result := range t.dev {
			if !kept[i] && pkg.Name() == result.Name() {
				t.nonDev = append(t.nonDev, result)
				kept[i] = true
			}
		}
	}
	var dev []packages.Interface
	for i, pkg := range t.dev {
		if !kept[i] {
			dev = append(dev, pkg)
		}
	}
	t.dev = dev
}

// NewLockPackages lists the packages for the lock file's packages or packages-dev, without aliases.
// With updateMirrors, packages kept at their locked version keep the locked package with fresh URLs.
func (t *LockTransaction) NewLockPackages(devMode, updateMirrors bool) []packages.Interface {
	source := t.nonDev
	if devMode {
		source = t.dev
	}
	result := []packages.Interface{}
	for _, pkg := range source {
		if _, ok := pkg.(*packages.Alias); ok {
			continue
		}
		if updateMirrors && !t.present[pkg] {
			pkg = t.updateMirrorAndUrls(pkg)
		}
		result = append(result, pkg)
	}
	return result
}

var (
	knownDistHost = lazyregexp.New(`(?i)^https?://(?:(?:www\.)?bitbucket\.org|(api\.)?github\.com|(?:www\.)?gitlab\.com)/`)
	hexRun        = lazyregexp.New(`(?i)[a-f0-9]{40}`)
)

// updateMirrorAndUrls returns the present package with the same version and source type, its source
// URL, mirrors and known-format dist URL taken from pkg.
func (t *LockTransaction) updateMirrorAndUrls(pkg packages.Interface) packages.Interface {
	data := pkg.Data()
	for _, present := range t.presentMap {
		if pkg.Name() != present.Name() || pkg.Version() != present.Version() {
			continue
		}
		presentData := present.Data()
		if presentData.SourceReference == nil || !equalRefs(presentData.SourceType, data.SourceType) {
			continue
		}
		if _, isAlias := present.(*packages.Alias); !isAlias {
			presentData.SourceURL = data.SourceURL
			presentData.SourceMirrors = data.SourceMirrors
		}
		if !equalRefs(presentData.DistType, data.DistType) {
			return present
		}
		if data.DistURL != nil && presentData.DistReference != nil && knownDistHost.MatchString(*data.DistURL) {
			url := replaceDistReference(*data.DistURL, *presentData.DistReference)
			presentData.DistURL = &url
		}
		presentData.DistMirrors = data.DistMirrors
		return present
	}
	return pkg
}

// replaceDistReference is preg_replace('{(?<=/|sha=)[a-f0-9]{40}(?=/|$)}i'), which Go's regexp cannot
// express: it swaps 40-character hashes after "/" or "sha=" and before "/" or the end.
func replaceDistReference(url, reference string) string {
	var out strings.Builder
	last := 0
	for start := 0; start <= len(url)-40; {
		loc := hexRun.FindStringIndex(url[start:])
		if loc == nil {
			break
		}
		from, to := start+loc[0], start+loc[1]
		before := url[:from]
		if (strings.HasSuffix(before, "/") || strings.HasSuffix(strings.ToLower(before), "sha=")) && (to == len(url) || url[to] == '/') {
			out.WriteString(url[last:from])
			out.WriteString(reference)
			last = to
			start = to
			continue
		}
		start = from + 1
	}
	out.WriteString(url[last:])
	return out.String()
}

// ResultPackages lists every installed package of the solution, aliases included.
func (t *LockTransaction) ResultPackages() []packages.Interface { return t.all }

// Aliases keeps the root aliases whose package is in the result as an alias, sorted by package name.
func (t *LockTransaction) Aliases(aliases []packages.RootAlias) []packages.RootAlias {
	remaining := slices.Clone(aliases)
	taken := make([]bool, len(remaining))
	var used []packages.RootAlias
	for _, pkg := range t.all {
		if _, ok := pkg.(*packages.Alias); !ok {
			continue
		}
		for i, alias := range remaining {
			if !taken[i] && alias.Package == pkg.Name() {
				used = append(used, alias)
				taken[i] = true
			}
		}
	}
	slices.SortStableFunc(used, func(a, b packages.RootAlias) int { return strings.Compare(a.Package, b.Package) })
	return used
}
