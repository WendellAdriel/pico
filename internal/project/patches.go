package project

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/install"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/patches"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// patchesPlugin is the plugin whose patches Pico applies itself.
const patchesPlugin = "cweagans/composer-patches"

// handledNatively reports whether Pico does a plugin's work itself, so the plugin need not run: version 2 of
// composer-patches. Its 1.x releases read another configuration and run as plugins.
func handledNatively(pkg packages.Interface) bool {
	return pkg.Name() == patchesPlugin && !strings.HasPrefix(pkg.Version(), "1.")
}

// patchesEnabled reports whether Pico patches the project: it installs composer-patches 2, its root package
// defines patches, or the patches file exists. composer-patches 1.x applies its own patches.
func (p *Project) patchesEnabled(installed []packages.Interface) bool {
	for _, pkg := range installed {
		if pkg.Name() == patchesPlugin {
			return handledNatively(pkg)
		}
	}
	extra, _ := phpjson.Path(p.Manifest, "extra").(*phpjson.Array)
	if defs, ok := phpjson.Path(extra, "patches").(*phpjson.Array); ok && defs.Len() > 0 {
		return true
	}
	file := p.patchesFile()
	if file == "" {
		return false
	}
	_, err := os.Stat(file)
	return err == nil
}

// patchesFile is the absolute path of the patches file the configuration names, or "" without one.
func (p *Project) patchesFile() string {
	extra, _ := phpjson.Path(p.Manifest, "extra").(*phpjson.Array)
	file := patches.ReadConfig(extra, p.Getenv).PatchesFile
	if file == "" || filepath.IsAbs(file) {
		return file
	}
	return filepath.Join(p.Dir, file)
}

// preparePatches gives the installer the project's patches, once patches.lock.json is in step with them.
// installed lists the packages vendor/ will hold. With check set, patches.lock.json is never written.
func (p *Project) preparePatches(m *install.Manager, installed []packages.Interface, check bool) error {
	if !p.patchesEnabled(installed) {
		return nil
	}
	cacheDir, err := p.Config.Get("cache-dir", 0)
	if err != nil {
		return err
	}
	extra, _ := phpjson.Path(p.Manifest, "extra").(*phpjson.Array)
	plan, err := patches.Prepare(patches.Options{
		Ctx:    p.Ctx,
		Out:    p.IO,
		Getenv: p.Getenv,
		Sources: patches.Sources{Extra: extra, Dir: p.Dir, LockData: func() (*phpjson.Array, error) {
			if p.locker != nil {
				if locked, err := p.locker.IsLocked(); err != nil || !locked {
					return nil, err
				}
				return p.locker.LockData()
			}
			if lock, err := readComposerLock(p.Paths.ComposerLock); err != nil || lock != nil {
				return lock, err
			}
			if !fsutil.Exists(p.Paths.PicoLock) {
				return nil, nil
			}
			return p.installedLockData()
		}},
		ComposerFile: p.Paths.Composer,
		HTTP:         p.HTTP,
		CacheDir:     phpjson.ToString(cacheDir),
		Frozen:       p.Frozen,
		Offline:      m.Offline,
		Check:        check,
		Git:          gitutil.New(p.Ctx, p.Environ),
	})
	if err != nil {
		return err
	}
	m.Patches = plan
	return nil
}

// readComposerLock is composer.lock's data, or nil when there is none.
func readComposerLock(path string) (*phpjson.Array, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- the project's composer.lock.
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	decoded, err := phpjson.Decode(data, true)
	if err != nil {
		return nil, err
	}
	lock, _ := decoded.(*phpjson.Array)
	if lock == nil || !lock.Isset("packages") {
		return nil, nil
	}
	return lock, nil
}

// installedLockData stands in for composer.lock when only pico.lock exists: the name and extra of each
// installed package that require needs, which are what the lock's "packages" would list.
func (p *Project) installedLockData() (*phpjson.Array, error) {
	installed, err := p.Local.Packages()
	if err != nil {
		return nil, err
	}
	list := phpjson.NewArray()
	for _, pkg := range installed {
		if _, alias := pkg.(*packages.Alias); alias || slices.Contains(p.Local.DevPackageNames, pkg.Name()) {
			continue
		}
		entry := phpjson.NewArray()
		entry.SetString("name", pkg.PrettyName())
		if extra := pkg.Data().Extra; extra != nil {
			entry.SetString("extra", extra)
		}
		list.Append(entry)
	}
	data := phpjson.NewArray()
	data.SetString("packages", list)
	return data, nil
}
