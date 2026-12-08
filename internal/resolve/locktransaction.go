package resolve

import (
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/vcs"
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
		if err := validateLocalPaths(pkg); err != nil {
			return nil, err
		}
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

// LocalPathError is the SecurityException LockTransaction::validateLocalPaths throws (Composer a0cbd0659,
// unreleased at 2.11.3): a package from a remote Composer repository with a path dist or a local URL.
type LocalPathError struct {
	// repo is the repository's name in Composer's message, repoURL its sanitized URL for Pico's card.
	pkg, repo, repoURL, field, url string
}

func (e *LocalPathError) Error() string {
	if e.field == "" {
		return e.pkg + " from " + e.repo + " has a path dist, which is only allowed in local repositories."
	}
	return e.pkg + " from " + e.repo + " has a " + e.field + " pointing to a local path, which is only allowed in local repositories: " + e.url
}

// cardFields names Composer's fields in Pico's words.
var cardFields = map[string]string{"source.url": "source URL", "dist.url": "dist URL", "source mirror": "source mirror", "dist mirror": "dist mirror"}

func (e *LocalPathError) Card() ui.Card {
	from := "<pico-name>" + ui.Escape(e.pkg) + "</pico-name> comes from " + ui.Escape(e.repoURL) + ", but its "
	if e.field == "" {
		from += "dist is a path on this machine."
	} else {
		from += cardFields[e.field] + " points to a path on this machine: " + ui.Escape(e.url)
	}
	return ui.Card{Tone: ui.ToneError, Title: "Local path in remote package", Body: []string{
		from, "Only repositories on this machine may use local paths, so nothing was locked or installed.",
	}}
}

var remoteURL = lazyregexp.New(`(?i)^https?://`)

// phpTrim is PHP's trim() character list.
const phpTrim = " \t\n\r\x00\v"

// validateLocalPaths refuses a package from an http(s) Composer repository whose dist is a path or whose
// source, dist or mirror URL is local: once locked, nothing says the package came from a remote repository.
func validateLocalPaths(pkg packages.Interface) error {
	if _, ok := pkg.(*packages.Alias); ok {
		return nil
	}
	repo, ok := pkg.Repository().(*repository.Composer)
	if !ok || !remoteURL.MatchString(repo.URL()) {
		return nil
	}
	refuse := &LocalPathError{pkg: pkg.PrettyName(), repo: repo.Name(), repoURL: transport.Sanitize(repo.URL())}
	data := pkg.Data()
	if data.DistType != nil && strings.ToLower(strings.Trim(*data.DistType, phpTrim)) == "path" {
		return refuse
	}
	// Composer keys the URLs by field, so of several mirrors of one kind only the last is checked.
	for _, f := range []struct {
		field string
		url   *string
	}{{"source.url", data.SourceURL}, {"dist.url", data.DistURL}, {"source mirror", lastMirrorURL(data.SourceMirrors)}, {"dist mirror", lastMirrorURL(data.DistMirrors)}} {
		if f.url == nil {
			continue
		}
		trimmed := strings.Trim(*f.url, phpTrim)
		if (len(trimmed) >= 5 && strings.EqualFold(trimmed[:5], "file:")) || vcs.IsLocalPath(trimmed) {
			refuse.field, refuse.url = f.field, *f.url
			return refuse
		}
	}
	return nil
}

// lastMirrorURL is the url of the last mirror in a package's mirror list, or nil without mirrors.
func lastMirrorURL(mirrors any) *string {
	list, _ := mirrors.(*phpjson.Array)
	if list == nil {
		return nil
	}
	var last *string
	for _, value := range list.Values() {
		if mirror, _ := value.(*phpjson.Array); mirror != nil {
			raw, _ := mirror.GetString("url")
			url := phpjson.ToString(raw)
			last = &url
		}
	}
	return last
}
