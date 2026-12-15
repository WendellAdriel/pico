package repository

import (
	"errors"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/version"
)

// installedKind marks the repositories an Installed repository accepts: the lock, installed, root
// package and platform repositories.
type installedKind interface {
	Repository
	installedKind()
}

// CanonicalPackages is CanonicalPackagesTrait::getCanonicalPackages: one package per name, preferring
// a real package over an alias, with aliases unfolded.
func CanonicalPackages(repo Repository) ([]packages.Interface, error) {
	pkgs, err := repo.Packages()
	if err != nil {
		return nil, err
	}
	var names []string
	byName := map[string]packages.Interface{}
	for _, pkg := range pkgs {
		current, seen := byName[pkg.Name()]
		if !seen {
			names = append(names, pkg.Name())
		}
		if _, alias := current.(*packages.Alias); !seen || alias {
			byName[pkg.Name()] = pkg
		}
	}
	canonical := make([]packages.Interface, 0, len(names))
	for _, name := range names {
		pkg := byName[name]
		for {
			alias, ok := pkg.(*packages.Alias)
			if !ok {
				break
			}
			pkg = alias.AliasOf()
		}
		canonical = append(canonical, pkg)
	}
	return canonical, nil
}

// Lock is LockArrayRepository: the packages a lock file lists.
type Lock struct{ Array }

// NewLock returns an empty lock repository.
func NewLock() *Lock {
	r := &Lock{}
	r.owner = r
	return r
}

// Name is "lock repo".
func (r *Lock) Name() string   { return "lock repo" }
func (r *Lock) installedKind() {}

// RootPackage is RootPackageRepository: the root package alone.
type RootPackage struct{ Array }

// NewRootPackage holds pkg, the root package or its alias.
func NewRootPackage(pkg packages.Interface) (*RootPackage, error) {
	r := &RootPackage{}
	r.owner = r
	if err := r.AddPackage(pkg); err != nil {
		return nil, err
	}
	return r, nil
}

// Name is "root package repo".
func (r *RootPackage) Name() string   { return "root package repo" }
func (r *RootPackage) installedKind() {}

// Platform is PlatformRepository as a repository: the platform packages after config.platform.
type Platform struct {
	Array
	platform *platform.Repository
}

// NewPlatform holds the packages of a probed platform.
func NewPlatform(p *platform.Repository) (*Platform, error) {
	r := &Platform{platform: p}
	r.owner = r
	for _, pkg := range p.Packages {
		if err := r.AddPackage(pkg); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// Name is "platform repo".
func (r *Platform) Name() string { return "platform repo" }

// Platform is the probed platform, with the packages config.platform disabled.
func (r *Platform) Platform() *platform.Repository { return r.platform }
func (r *Platform) installedKind()                 {}

// InstalledArray is InstalledArrayRepository: installed packages held in memory.
type InstalledArray struct {
	Array
	DevPackageNames []string
}

// NewInstalledArray returns an empty in-memory installed repository.
func NewInstalledArray() *InstalledArray {
	r := &InstalledArray{}
	r.owner = r
	return r
}

// Name is "installed array repo (defining N packages)".
func (r *InstalledArray) Name() string { return "installed " + r.Array.Name() }

// IsFresh reports an empty repository, as Composer cannot tell empty from new in memory.
func (r *InstalledArray) IsFresh() bool {
	count, _ := r.Count()
	return count == 0
}
func (r *InstalledArray) installedKind() {}

// Filesystem is FilesystemRepository: a JSON package list such as installed.json.
type Filesystem struct {
	Array
	file *jsonfile.File
	// inFile is the package list the file held when last read or written.
	inFile []packages.Interface
	// DevPackageNames lists the packages installed for require-dev.
	DevPackageNames []string
	// DevMode is the file's "dev" flag, or nil when the file does not set it.
	DevMode *bool
	// RestoreHeaders puts back the HTTP headers that writing left out, as the repository manager does.
	RestoreHeaders func(pkg packages.Interface)
	// RemoveRestorableHeaders drops the HTTP headers RestoreHeaders can put back, before writing.
	RemoveRestorableHeaders func(pkg packages.Interface, data *phpjson.Array) *phpjson.Array
	// RootPackage turns on installed.php and InstalledVersions.php, which describe it too.
	RootPackage packages.Interface
}

// NewFilesystem reads the package list at path when its packages are first needed.
func NewFilesystem(path string) *Filesystem {
	r := &Filesystem{file: jsonfile.New(path)}
	r.owner, r.load = r, r.initialize
	return r
}

// Path is the file the packages come from.
func (r *Filesystem) Path() string { return r.file.Path }

// InstalledFilesystem is InstalledFilesystemRepository: vendor/composer/installed.json.
type InstalledFilesystem struct{ Filesystem }

// Content is installed.json as the last read or write left it, while the repository still holds the
// packages the file held, or "" otherwise. It names every package's data, so it can stand for them in a
// cache key.
func (r *Filesystem) Content() string {
	if r.inFile == nil {
		return ""
	}
	current, err := CanonicalPackages(r)
	if err != nil || !slices.Equal(current, r.inFile) {
		return ""
	}
	return r.file.Content()
}

// AfterLoad runs check once the packages are loaded: now when they already are, otherwise right after the
// file is first read, so a run that never needs the packages never reads the file.
func (r *Filesystem) AfterLoad(check func() error) error {
	if r.initialized {
		return check()
	}
	read := r.load
	r.load = func() error {
		if err := read(); err != nil {
			return err
		}
		return check()
	}
	return nil
}

// NewInstalledFilesystem reads the installed repository at path when its packages are first needed.
func NewInstalledFilesystem(path string) *InstalledFilesystem {
	r := &InstalledFilesystem{Filesystem{file: jsonfile.New(path)}}
	r.owner, r.load = r, r.initialize
	return r
}

// Name is "installed array repo (defining N packages)", as Composer names it.
// SetDevPackageNames is setDevPackageNames: the installer lists the require-dev packages before installing.
func (r *InstalledFilesystem) SetDevPackageNames(names []string) { r.DevPackageNames = names }

func (r *InstalledFilesystem) Name() string { return "installed " + r.Array.Name() }

// IsFresh reports that no installed.json exists yet.
func (r *InstalledFilesystem) IsFresh() bool  { return !r.file.Exists() }
func (r *InstalledFilesystem) installedKind() {}

func (r *Filesystem) initialize() error {
	if !r.file.Exists() {
		return nil
	}
	list, err := r.readPackages()
	if err != nil {
		return &InvalidError{Message: "Invalid repository data in " + r.file.Path + ", packages could not be loaded: [" + exceptionClass(err) + "] " + err.Error()}
	}
	loader := packages.Loader{LoadOptions: true}
	for _, data := range list.Values() {
		config, _ := data.(*phpjson.Array)
		pkg, err := loader.Load(config, packages.KindComplete)
		if err != nil {
			return err
		}
		if r.RestoreHeaders != nil {
			r.RestoreHeaders(pkg)
		}
		if err := r.AddPackage(pkg); err != nil {
			return err
		}
	}
	r.inFile, err = CanonicalPackages(r)
	return err
}

func (r *Filesystem) readPackages() (*phpjson.Array, error) {
	parsed, err := r.file.Read()
	if err != nil {
		return nil, err
	}
	data, _ := parsed.(*phpjson.Array)
	list := parsed
	if v := data.Value("packages"); v != nil {
		list = v
	}
	if names, ok := data.Value("dev-package-names").(*phpjson.Array); ok {
		r.DevPackageNames = nil
		for _, name := range names.Values() {
			r.DevPackageNames = append(r.DevPackageNames, phpjson.ToString(name))
		}
	}
	if dev := data.Value("dev"); dev != nil {
		mode := phpjson.Truthy(dev)
		r.DevMode = &mode
	}
	packagesList, ok := list.(*phpjson.Array)
	if !ok {
		return nil, errors.New("Could not parse package list from the repository")
	}
	return packagesList, nil
}

// exceptionClass names the PHP exception Composer would have caught for err.
func exceptionClass(err error) string {
	var parsing *jsonfile.ParsingError
	switch {
	case errors.As(err, &parsing):
		return `Seld\JsonLint\ParsingException`
	case strings.HasPrefix(err.Error(), "Could not read "):
		return "RuntimeException"
	}
	return "UnexpectedValueException"
}

// Installed is InstalledRepository: the installed, locked, root and platform packages queried as one.
type Installed struct {
	Composite
}

// LogicError is LogicException: a repository combination Composer refuses.
type LogicError struct{ Message string }

func (e *LogicError) Error() string { return e.Message }

// NewInstalled combines installed-side repositories.
func NewInstalled(repos ...Repository) (*Installed, error) {
	r := &Installed{}
	for _, repo := range repos {
		if err := r.AddRepository(repo); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// AddRepository accepts only lock, installed, root package and platform repositories.
func (r *Installed) AddRepository(repo Repository) error {
	if _, ok := repo.(installedKind); !ok {
		return &LogicError{"An InstalledRepository can not contain a repository of type " + className(repo) + " (" + repo.Name() + ")"}
	}
	r.repos = append(r.repos, repo)
	return nil
}

// Name is "installed repo (<names>)".
func (r *Installed) Name() string { return "installed repo (" + joinNames(r.repos) + ")" }

// FindPackagesWithReplacersAndProviders finds the packages named name, or replacing or providing it,
// that match constraint.
func (r *Installed) FindPackagesWithReplacersAndProviders(name string, constraint version.Constraint) ([]packages.Interface, error) {
	name = strings.ToLower(name)
	var matches []packages.Interface
	for _, repo := range r.repos {
		pkgs, err := repo.Packages()
		if err != nil {
			return nil, err
		}
	candidates:
		for _, candidate := range pkgs {
			if candidate.Name() == name {
				if matchesVersion(constraint, candidate.Version()) {
					matches = append(matches, candidate)
				}
				continue
			}
			for _, link := range append(candidate.Links(packages.Provide), candidate.Links(packages.Replace)...) {
				if link.Target == name && (constraint == nil || constraint.Matches(link.Constraint)) {
					matches = append(matches, candidate)
					continue candidates
				}
			}
		}
	}
	return matches, nil
}

// className is the Composer class a repository ports, for messages that name it.
func className(repo Repository) string {
	switch repo.(type) {
	case *Composer:
		return `Composer\Repository\ComposerRepository`
	case *Package:
		return `Composer\Repository\PackageRepository`
	case *Path:
		return `Composer\Repository\PathRepository`
	case *Artifact:
		return `Composer\Repository\ArtifactRepository`
	case *Filter:
		return `Composer\Repository\FilterRepository`
	case *Installed:
		return `Composer\Repository\InstalledRepository`
	case *Composite:
		return `Composer\Repository\CompositeRepository`
	}
	return `Composer\Repository\ArrayRepository`
}
