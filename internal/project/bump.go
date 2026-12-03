package project

import (
	"errors"
	"os"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/version"
)

// ErrLockOutdated is bump's error when the lock no longer matches composer.json.
var ErrLockOutdated = errors.New("The lock file is not up to date with the latest changes in composer.json. Run the appropriate `update` to fix that before you use the `bump` command.")

// BumpUpdate is one requirement bump raises: Type is the section, require or require-dev, from its old constraint to To.
type BumpUpdate struct {
	Type, Name, From, To string
}

var bumpFilterConstraint = lazyregexp.New(`[:= ].+`)

// BumpUpdates is the planning half of BumpCommand::doBump: the requirements whose lower bound can rise to
// the locked version, or the installed one without a lock, and whether it read the lock. devOnly keeps
// require-dev, noDevOnly require, and filter, names that may carry a constraint as update passes them,
// keeps the packages it names.
func (p *Project) BumpUpdates(devOnly, noDevOnly bool, filter []string) ([]BumpUpdate, bool, error) {
	find, fromLock, err := p.bumpSource()
	if err != nil {
		return nil, false, err
	}
	var sections []string
	if !devOnly {
		sections = append(sections, "require")
	}
	if !noDevOnly {
		sections = append(sections, "require-dev")
	}
	var names func(string) bool
	if len(filter) > 0 {
		var patterns []string
		for _, name := range filter {
			patterns = append(patterns, strings.ToLower(bumpFilterConstraint.ReplaceAllString(name, "")))
		}
		slices.Sort(patterns)
		names = packages.NamesToRegexp(slices.Compact(patterns)).MatchString
	}
	var updates []BumpUpdate
	for _, section := range sections {
		linkType := packages.Require
		if section == "require-dev" {
			linkType = packages.DevRequire
		}
		for _, link := range p.Root.Links(linkType) {
			if names != nil && !names(link.Target) || packages.IsPlatformPackage(link.Target) {
				continue
			}
			pkg, err := find(link.Target)
			if err != nil {
				return nil, false, err
			}
			if pkg == nil {
				continue
			}
			bumped, err := bumpLink(link, pkg)
			if err != nil {
				return nil, false, err
			}
			if bumped != link.PrettyConstraint {
				updates = append(updates, BumpUpdate{Type: section, Name: link.Target, From: link.PrettyConstraint, To: bumped})
			}
		}
	}
	return updates, fromLock, nil
}

// bumpSource finds a package where bump looks for it: in the lock, which must be fresh, or among the
// installed packages when there is no lock. With lock turned off it reads the lock as Composer does.
func (p *Project) bumpSource() (func(string) (packages.Interface, error), bool, error) {
	// After an update, its locker holds the lock it wrote, as Composer's bump reuses the update's.
	locker := p.locker
	if locker == nil {
		var err error
		if locker, err = p.readLocker(); err != nil {
			return nil, false, err
		}
	}
	lockEnabled, err := p.Config.Get("lock", 0)
	if err != nil {
		return nil, false, err
	}
	locked, err := locker.IsLocked()
	if err != nil {
		return nil, false, err
	}
	if phpjson.Truthy(lockEnabled) && !locked {
		return func(name string) (packages.Interface, error) { return p.Local.FindPackage(name, nil) }, false, nil
	}
	if phpjson.Truthy(lockEnabled) {
		fresh, err := locker.IsFresh()
		if err != nil {
			return nil, false, err
		}
		if !fresh {
			return nil, false, ErrLockOutdated
		}
	}
	repo, err := locker.LockedRepository(true)
	if err != nil {
		return nil, false, err
	}
	p.locker = locker
	return func(name string) (packages.Interface, error) { return repo.FindPackage(name, nil) }, true, nil
}

// bumpLink is bumpRequirement for a link: a dev version stands as its branch alias, and one without an
// alias keeps its constraint.
func bumpLink(link *packages.Link, pkg packages.Interface) (string, error) {
	if alias, ok := pkg.(*packages.Alias); ok {
		pkg = alias.AliasOf()
	}
	installed := pkg.Version()
	if strings.HasPrefix(installed, "dev-") {
		alias, err := packages.BranchAlias(packages.Dump(pkg))
		if err != nil || alias == "" {
			return link.PrettyConstraint, err
		}
		installed = alias
	}
	return version.BumpRequirement(link.Constraint, installed)
}

// WriteBump writes updates into composer.json, by text edits as JsonManipulator makes them or else by
// rewriting the file, then records the new content hash in the lock when there is one, and reports that.
func (p *Project) WriteBump(updates []BumpUpdate) (bool, error) {
	if err := writeBumpCleanly(p.Paths.Composer, updates); err != nil {
		return false, err
	}
	lockEnabled, err := p.Config.Get("lock", 0)
	if err != nil || len(updates) == 0 || !phpjson.Truthy(lockEnabled) {
		return false, err
	}
	if p.locker == nil {
		if p.locker, err = p.readLocker(); err != nil {
			return false, err
		}
	}
	locked, err := p.locker.IsLocked()
	if err != nil || !locked {
		return false, err
	}
	return true, p.UpdateLockHash(nil)
}

func writeBumpCleanly(path string, updates []BumpUpdate) error {
	contents, err := os.ReadFile(path) // #nosec G304 -- the project's composer.json.
	if err != nil {
		return errors.New("Unable to read " + path + " contents.")
	}
	manipulator, err := jsonfile.NewManipulator(string(contents))
	if err != nil {
		return err
	}
	clean := true
	for _, update := range updates {
		added, err := manipulator.AddLink(update.Type, update.Name, update.To, false)
		if err != nil {
			return err
		}
		if !added {
			clean = false
			break
		}
	}
	if clean {
		return fsutil.SafeFilePutContents(path, []byte(manipulator.Contents()), 0o666)
	}
	file := jsonfile.New(path)
	data, err := file.Read()
	if err != nil {
		return err
	}
	root, _ := data.(*phpjson.Array)
	for _, update := range updates {
		section, _ := root.GetString(update.Type)
		links, ok := section.(*phpjson.Array)
		if !ok {
			links = phpjson.NewArray()
			root.SetString(update.Type, links)
		}
		links.SetString(update.Name, update.To)
	}
	return file.Write(root)
}
