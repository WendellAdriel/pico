package lock

import (
	"crypto/md5" // #nosec G501 -- Composer's lock "hash" is an md5 of composer.json, not a security check.
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpsort"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// PluginAPIVersion is the plugin-api-version Composer 2.11 writes to composer.lock.
const PluginAPIVersion = "2.11.0"

// File is where lock data lives: composer.lock on disk, or memory in tests.
type File interface {
	Exists() bool
	// Read decodes the file with PHP arrays for JSON objects, as json_decode($data, true).
	Read() (*phpjson.Array, error)
	Write(data *phpjson.Array) error
}

// Locker is Composer's Locker: it reads the locked packages and writes new lock data.
type Locker struct {
	file              File
	hash, contentHash string
	// PackageTime returns the commit time of a dev package installed from source, or "".
	PackageTime func(pkg packages.Interface) string
	// RemoveRestorableHeaders drops the HTTP headers the repository manager can restore later.
	RemoveRestorableHeaders func(pkg packages.Interface, spec *phpjson.Array) *phpjson.Array
	// Warn shows a warning. Nil drops it.
	Warn func(ui.Notice)

	cache              *phpjson.Array
	virtualFileWritten bool
}

// NewLocker reads freshness from the composer.json contents the lock must match.
func NewLocker(file File, composerContents []byte) (*Locker, error) {
	contentHash, err := ContentHash(composerContents)
	if err != nil {
		return nil, err
	}
	sum := md5.Sum(composerContents) // #nosec G401 -- see the import comment.
	return &Locker{file: file, hash: hex.EncodeToString(sum[:]), contentHash: contentHash}, nil
}

// IsLocked reports whether lock data with a packages key exists.
func (l *Locker) IsLocked() (bool, error) {
	if !l.virtualFileWritten && !l.file.Exists() {
		return false, nil
	}
	data, err := l.LockData()
	if err != nil {
		return false, err
	}
	return data.Isset("packages"), nil
}

// IsFresh compares the file's content-hash, or its legacy hash, with composer.json.
func (l *Locker) IsFresh() (bool, error) {
	data, err := l.file.Read()
	if err != nil {
		return false, err
	}
	if hash, _ := data.GetString("content-hash"); phpjson.Truthy(hash) {
		return hash == l.contentHash, nil
	}
	if hash, _ := data.GetString("hash"); phpjson.Truthy(hash) {
		return hash == l.hash, nil
	}
	return false, nil
}

// LockData is the decoded lock, read once and cached.
func (l *Locker) LockData() (*phpjson.Array, error) {
	if l.cache != nil {
		return l.cache, nil
	}
	if !l.file.Exists() {
		return nil, errors.New("No lockfile found. Unable to read locked packages")
	}
	data, err := l.file.Read()
	if err != nil {
		return nil, err
	}
	l.cache = data
	return data, nil
}

// LockedRepository loads the locked packages, the dev ones too with withDevReqs, plus the root aliases.
func (l *Locker) LockedRepository(withDevReqs bool) (*repository.Lock, error) {
	data, err := l.LockData()
	if err != nil {
		return nil, err
	}
	repo := repository.NewLock()
	locked := arrayValues(get(data, "packages"))
	if withDevReqs {
		dev, ok := get(data, "packages-dev").(*phpjson.Array)
		if !data.Isset("packages-dev") || !ok {
			return nil, errors.New("The lock file does not contain require-dev information, run install with the --no-dev option or delete it and run composer update to generate a new lock file.")
		}
		locked = append(locked, dev.Values()...)
	}
	if len(locked) == 0 {
		return repo, nil
	}
	if first, ok := locked[0].(*phpjson.Array); !ok || !first.Isset("name") {
		return nil, errors.New(`Your composer.lock is invalid. Run "composer update" to generate a new one.`)
	}
	byName := map[string]*packages.Package{}
	for _, raw := range locked {
		info, _ := raw.(*phpjson.Array)
		pkg, err := packages.Loader{LoadOptions: true}.Load(info, packages.KindComplete)
		if err != nil {
			return nil, err
		}
		if err := repo.AddPackage(pkg); err != nil {
			return nil, err
		}
		byName[pkg.Name()] = pkg.Data()
	}
	for _, raw := range arrayValues(get(data, "aliases")) {
		alias, _ := raw.(*phpjson.Array)
		of, ok := byName[phpjson.ToString(get(alias, "package"))]
		if !ok {
			continue
		}
		aliasPkg := packages.NewAlias(of, phpjson.ToString(get(alias, "alias_normalized")), phpjson.ToString(get(alias, "alias")))
		aliasPkg.RootPackageAlias = true
		if err := repo.AddPackage(aliasPkg); err != nil {
			return nil, err
		}
	}
	return repo, nil
}

// DevPackageNames lists the lowercase names in packages-dev.
func (l *Locker) DevPackageNames() ([]string, error) {
	data, err := l.LockData()
	if err != nil {
		return nil, err
	}
	var names []string
	for _, raw := range arrayValues(get(data, "packages-dev")) {
		names = append(names, strings.ToLower(phpjson.ToString(get(raw.(*phpjson.Array), "name"))))
	}
	return names, nil
}

// PlatformRequirements is the lock's platform links, the platform-dev ones too with withDevReqs.
func (l *Locker) PlatformRequirements(withDevReqs bool) (packages.Links, error) {
	data, err := l.LockData()
	if err != nil {
		return nil, err
	}
	return platform.LockRequirements(data, withDevReqs)
}

// MinimumStability is the locked minimum-stability, "stable" when missing.
func (l *Locker) MinimumStability() (string, error) {
	data, err := l.LockData()
	if err != nil {
		return "", err
	}
	if value, ok := data.GetString("minimum-stability"); ok && value != nil {
		return phpjson.ToString(value), nil
	}
	return "stable", nil
}

// StabilityFlags is the locked stability-flags, empty when missing.
func (l *Locker) StabilityFlags() (*phpjson.Array, error) {
	data, err := l.LockData()
	if err != nil {
		return nil, err
	}
	if flags, ok := get(data, "stability-flags").(*phpjson.Array); ok {
		return flags, nil
	}
	return phpjson.NewArray(), nil
}

// PreferStable is the locked prefer-stable, nil for old lock files without it.
func (l *Locker) PreferStable() (*bool, error) { return l.optionalBool("prefer-stable") }

// PreferLowest is the locked prefer-lowest, nil for old lock files without it.
func (l *Locker) PreferLowest() (*bool, error) { return l.optionalBool("prefer-lowest") }

func (l *Locker) optionalBool(key string) (*bool, error) {
	data, err := l.LockData()
	if err != nil {
		return nil, err
	}
	value := get(data, key)
	if value == nil {
		return nil, nil
	}
	truthy := phpjson.Truthy(value)
	return &truthy, nil
}

// PlatformOverrides is the locked platform-overrides, nil when missing.
func (l *Locker) PlatformOverrides() (*phpjson.Array, error) {
	data, err := l.LockData()
	if err != nil {
		return nil, err
	}
	overrides, _ := get(data, "platform-overrides").(*phpjson.Array)
	return overrides, nil
}

// Aliases is the lock's root aliases.
func (l *Locker) Aliases() ([]packages.RootAlias, error) {
	data, err := l.LockData()
	if err != nil {
		return nil, err
	}
	var aliases []packages.RootAlias
	for _, raw := range arrayValues(get(data, "aliases")) {
		alias, _ := raw.(*phpjson.Array)
		aliases = append(aliases, packages.RootAlias{
			Package:         phpjson.ToString(get(alias, "package")),
			Version:         phpjson.ToString(get(alias, "version")),
			Alias:           phpjson.ToString(get(alias, "alias")),
			AliasNormalized: phpjson.ToString(get(alias, "alias_normalized")),
		})
	}
	return aliases, nil
}

// Contents is the data setLockData writes.
type Contents struct {
	Packages []packages.Interface
	// DevPackages nil writes packages-dev as null.
	DevPackages       []packages.Interface
	Platform          *phpjson.Array
	PlatformDev       *phpjson.Array
	Aliases           []packages.RootAlias
	MinimumStability  string
	StabilityFlags    *phpjson.Array
	PreferStable      bool
	PreferLowest      bool
	PlatformOverrides *phpjson.Array
}

// SetLockData builds the lock and writes it when it changed, or with write false keeps it in memory
// only. It reports whether the lock changed.
func (l *Locker) SetLockData(c Contents, write bool) (bool, error) {
	locked, err := l.lockPackages(c.Packages)
	if err != nil {
		return false, err
	}
	var dev *phpjson.Array
	if c.DevPackages != nil {
		if dev, err = l.lockPackages(c.DevPackages); err != nil {
			return false, err
		}
	}
	data := lockData(l.contentHash, locked, dev, c)

	isLocked, err := l.IsLocked()
	if err != nil {
		// Composer treats an unparsable lock file as missing here.
		isLocked = false
	}
	if isLocked {
		current, err := l.LockData()
		if err != nil {
			return false, err
		}
		if phpjson.Equal(data, current) {
			return false, nil
		}
	}
	if write {
		if err := l.file.Write(data); err != nil {
			return false, err
		}
		l.cache, l.virtualFileWritten = nil, false
		return true, nil
	}
	decoded, err := phpjson.DecodeString(phpjson.MustEncode(data, phpjson.ComposerFlags), true)
	if err != nil {
		return false, err
	}
	l.cache, l.virtualFileWritten = decoded.(*phpjson.Array), true
	return true, nil
}

// lockData lays out the lock file as setLockData does. A nil dev writes packages-dev as null.
func lockData(contentHash string, locked, dev *phpjson.Array, c Contents) *phpjson.Array {
	aliases := phpjson.NewArray()
	for _, alias := range c.Aliases {
		ver := alias.Version
		if ver == "dev-master" || ver == "dev-trunk" || ver == "dev-default" {
			ver = version.DefaultBranchAlias
		}
		entry := phpjson.NewArray()
		entry.SetString("package", alias.Package)
		entry.SetString("version", ver)
		entry.SetString("alias", alias.Alias)
		entry.SetString("alias_normalized", alias.AliasNormalized)
		aliases.Append(entry)
	}
	data := phpjson.NewArray()
	data.SetString("_readme", phpjson.List(
		"This file locks the dependencies of your project to a known state",
		"Read more about it at https://getcomposer.org/doc/01-basic-usage.md#installing-dependencies",
		"This file is @gener"+"ated automatically",
	))
	data.SetString("content-hash", contentHash)
	data.SetString("packages", locked)
	data.SetString("packages-dev", nil)
	data.SetString("aliases", aliases)
	data.SetString("minimum-stability", c.MinimumStability)
	data.SetString("stability-flags", orEmpty(c.StabilityFlags).Clone())
	data.SetString("prefer-stable", c.PreferStable)
	data.SetString("prefer-lowest", c.PreferLowest)
	if dev != nil {
		data.SetString("packages-dev", dev)
	}
	data.SetString("platform", orEmpty(c.Platform).Clone())
	data.SetString("platform-dev", orEmpty(c.PlatformDev).Clone())
	if c.PlatformOverrides.Len() > 0 {
		data.SetString("platform-overrides", c.PlatformOverrides)
	}
	data.SetString("plugin-api-version", PluginAPIVersion)
	fixupJSONDataType(data)
	return data
}

// fixupJSONDataType writes empty maps as JSON objects and sorts the stability flags.
func fixupJSONDataType(data *phpjson.Array) {
	for _, key := range []string{"stability-flags", "platform", "platform-dev"} {
		if value, ok := get(data, key).(*phpjson.Array); ok && !value.Object && value.Len() == 0 {
			data.SetString(key, phpjson.NewObject())
		}
	}
	flags, ok := get(data, "stability-flags").(*phpjson.Array)
	if !ok || flags.Object {
		return
	}
	keys := flags.Keys()
	slices.SortStableFunc(keys, func(a, b phpjson.Key) int { return strings.Compare(a.String(), b.String()) })
	sorted := phpjson.NewArray()
	for _, key := range keys {
		value, _ := flags.Get(key)
		sorted.Set(key, value)
	}
	data.SetString("stability-flags", sorted)
}

func (l *Locker) lockPackages(pkgs []packages.Interface) (*phpjson.Array, error) {
	var locked []*phpjson.Array
	var withHeaders []string
	for _, pkg := range pkgs {
		if _, ok := pkg.(*packages.Alias); ok {
			continue
		}
		spec, err := l.LockEntry(pkg)
		if err != nil {
			return nil, err
		}
		if phpjson.Path(spec, "transport-options", "http", "header") != nil {
			withHeaders = append(withHeaders, pkg.PrettyName())
		}
		locked = append(locked, spec)
	}
	if len(withHeaders) > 0 && l.Warn != nil {
		l.Warn(ui.Warning("<warning>The transport options of "+strings.Join(withHeaders, ", ")+" contain http headers which will be stored in composer.lock. If they contain credentials, configure them in auth.json or on a composer repository's options instead.</warning>",
			"HTTP headers go into the lock file", ui.Escape(strings.Join(withHeaders, ", ")+" set http headers in transport-options."),
			"Keep credentials in auth.json or in the repository's options instead."))
	}
	phpsort.Usort(locked, func(a, b *phpjson.Array) int {
		if c := strings.Compare(phpjson.ToString(get(a, "name")), phpjson.ToString(get(b, "name"))); c != 0 {
			return c
		}
		return strings.Compare(phpjson.ToString(get(a, "version")), phpjson.ToString(get(b, "version")))
	})
	list := phpjson.NewArray()
	for _, spec := range locked {
		list.Append(spec)
	}
	return list, nil
}

// LockEntry is one package as the lock file holds it.
func (l *Locker) LockEntry(pkg packages.Interface) (*phpjson.Array, error) {
	name, ver := pkg.PrettyName(), pkg.PrettyVersion()
	if !phpjson.Truthy(name) || !phpjson.Truthy(ver) {
		return nil, fmt.Errorf(`Package "%s" has no version or name and can not be locked`, packages.UniqueName(pkg))
	}
	spec := packages.Dump(pkg)
	spec.DeleteString("version_normalized")
	releaseTime, _ := spec.GetString("time")
	publishedTime, _ := spec.GetString("published-time")
	spec.DeleteString("time")
	spec.DeleteString("published-time")
	if source := pkg.Data().InstallationSource; pkg.IsDev() && source != nil && *source == "source" && l.PackageTime != nil {
		if commitTime := l.PackageTime(pkg); commitTime != "" {
			releaseTime = commitTime
		}
	}
	if releaseTime != nil {
		spec.SetString("time", releaseTime)
	}
	if publishedTime != nil {
		spec.SetString("published-time", publishedTime)
	}
	spec.DeleteString("installation-source")
	if l.RemoveRestorableHeaders != nil {
		spec = l.RemoveRestorableHeaders(pkg, spec)
	}
	return spec, nil
}

// MissingRequirementInfo is getMissingRequirementInfo: one line per root requirement the locked
// packages do not satisfy, then advice, or nothing when all are satisfied.
func (l *Locker) MissingRequirementInfo(root packages.Interface, includeDev bool) ([]string, error) {
	type requirementSet struct {
		withDev     bool
		linkType    string
		description string
	}
	sets := []requirementSet{{false, packages.Require, "Required"}}
	if includeDev {
		sets = append(sets, requirementSet{true, packages.DevRequire, "Required (in require-dev)"})
	}
	var info []string
	missing := false
	for _, set := range sets {
		locked, err := l.LockedRepository(set.withDev)
		if err != nil {
			return nil, err
		}
		rootRepo, err := repository.NewRootPackage(packages.Clone(root))
		if err != nil {
			return nil, err
		}
		installed, err := repository.NewInstalled(locked, rootRepo)
		if err != nil {
			return nil, err
		}
		for _, link := range root.Links(set.linkType) {
			if packages.IsPlatformPackage(link.Target) || link.PrettyConstraint == "self.version" {
				continue
			}
			matching, err := installed.FindPackagesWithReplacersAndProviders(link.Target, link.Constraint)
			if err != nil {
				return nil, err
			}
			if len(matching) > 0 {
				continue
			}
			missing = true
			results, err := installed.FindPackagesWithReplacersAndProviders(link.Target, nil)
			if err != nil {
				return nil, err
			}
			if len(results) == 0 {
				info = append(info, "- "+set.description+` package "`+link.Target+`" is not present in the lock file.`)
				continue
			}
			info = append(info, "- "+set.description+` package "`+link.Target+`" is in the lock file as "`+providerDescription(results[0], link.Target)+`" but that does not satisfy your constraint "`+link.PrettyConstraint+`".`)
		}
	}
	if missing {
		info = append(info,
			"This usually happens when composer files are incorrectly merged or the composer.json file is manually edited.",
			"Read more about correctly resolving merge conflicts https://getcomposer.org/doc/articles/resolving-merge-conflicts.md",
			`and prefer using the "require" command over editing the composer.json file directly https://getcomposer.org/doc/03-cli.md#require--r`,
		)
	}
	return info, nil
}

func providerDescription(provider packages.Interface, target string) string {
	if provider.Name() == target {
		return provider.PrettyVersion()
	}
	for _, kind := range []struct{ linkType, text string }{{packages.Replace, "replaced as %s by %s"}, {packages.Provide, "provided as %s by %s"}} {
		for _, link := range provider.Links(kind.linkType) {
			if link.Target == target {
				return fmt.Sprintf(kind.text, link.PrettyConstraint, provider.PrettyName()+" "+provider.PrettyVersion())
			}
		}
	}
	return provider.PrettyVersion()
}

func get(a *phpjson.Array, key string) any {
	if a == nil {
		return nil
	}
	value, _ := a.GetString(key)
	return value
}

func arrayValues(v any) []any {
	if a, ok := v.(*phpjson.Array); ok {
		return a.Values()
	}
	return nil
}

func orEmpty(a *phpjson.Array) *phpjson.Array {
	if a == nil {
		return phpjson.NewArray()
	}
	return a
}

// UpdateHash is Locker::updateHash: it records the content hash of the new composer.json contents
// without changing the locked packages. process, when set, edits the lock data first.
func (l *Locker) UpdateHash(composerContents []byte, process func(data *phpjson.Array)) error {
	data, err := l.file.Read()
	if err != nil {
		return err
	}
	contentHash, err := ContentHash(composerContents)
	if err != nil {
		return err
	}
	data.SetString("content-hash", contentHash)
	if process != nil {
		process(data)
	}
	fixupJSONDataType(data)
	if err := l.file.Write(data); err != nil {
		return err
	}
	sum := md5.Sum(composerContents) // #nosec G401 -- see the import comment.
	l.hash, l.contentHash = hex.EncodeToString(sum[:]), contentHash
	l.cache, l.virtualFileWritten = nil, false
	return nil
}

// SetStabilityFlags sets lock data's stability flags for the given packages, keeping the others.
func SetStabilityFlags(data *phpjson.Array, flags *phpjson.Array) {
	merged := phpjson.NewArray()
	if current, ok := get(data, "stability-flags").(*phpjson.Array); ok {
		for _, key := range current.Keys() {
			value, _ := current.Get(key)
			merged.Set(key, value)
		}
	}
	for _, key := range flags.Keys() {
		value, _ := flags.Get(key)
		merged.Set(key, value)
	}
	data.SetString("stability-flags", merged)
}
