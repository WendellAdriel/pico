package project

import (
	"errors"
	"fmt"
	"strings"

	"github.com/WendellAdriel/pico/internal/download"
	"github.com/WendellAdriel/pico/internal/install"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// lockDataFromPicoLock rebuilds the lock data an install reads when composer.lock is missing, stale or
// switched off (Phase 9 kickoff decision 3). Each package is its pico.lock line plus its own composer.json;
// during an install, a package with neither dist nor source takes its entry from the repository.
// When rebuild is set, the result becomes the composer.lock this install writes, so entries come from
// registry metadata for exactly the locked version where it can be found. Dev packages an install
// without them leaves out keep their pico.lock line only.
// Without m, every entry is its pico.lock line only.
func (p *Project) lockDataFromPicoLock(m *install.Manager, locker *lock.Locker, rebuild, devMode bool, platformOverrides *phpjson.Array) (*phpjson.Array, error) {
	entries := make([]*phpjson.Array, len(p.Lock.Lock.Packages))
	var withoutManifest, withoutMetadata []string
	var installed map[string]*phpjson.Array
	if m == nil {
		var err error
		if installed, err = p.installedEntries(); err != nil {
			return nil, err
		}
	}
	for i, locked := range p.Lock.Lock.Packages {
		if rebuild {
			if entry := p.registryEntry(locker, locked); entry != nil {
				entries[i] = entry
				continue
			}
			withoutMetadata = append(withoutMetadata, locked.Name)
		}
		fileless := locked.Dist.Type == "" && locked.Source.Type == ""
		if fileless && !rebuild && m != nil && locker != nil {
			// A package without files, such as a metapackage from an inline package repository, has no
			// composer.json to read, so its entry comes from the repository, as in composer.lock.
			if entry := p.registryEntry(locker, locked); entry != nil {
				entries[i] = entry
				continue
			}
		}
		data, err := locked.PackageData(nil)
		if err != nil {
			return nil, err
		}
		if manifest := installed[locked.Name+"@"+locked.Version]; manifest != nil {
			// Without a manager, the installed copy of the same release fills what pico.lock leaves out.
			if data, err = locked.PackageData(manifest); err != nil {
				return nil, err
			}
		} else if m != nil && (!locked.Dev || devMode || rebuild) {
			var manifest *phpjson.Array
			if !fileless {
				manifest, err = packageManifest(m, data)
				if m.Offline && errors.Is(err, download.ErrNotStored) {
					// The offline check lists it with every other missing input before anything changes.
					entries[i] = data
					continue
				}
				if err != nil {
					return nil, err
				}
			}
			if manifest == nil {
				withoutManifest = append(withoutManifest, locked.Name)
			} else if data, err = locked.PackageData(manifest); err != nil {
				return nil, err
			}
		}
		entries[i] = data
	}
	if len(withoutMetadata) > 0 {
		p.warn(ui.Warning("<warning>No registry metadata was found for "+strings.Join(withoutMetadata, ", ")+", so their composer.lock entries come from pico.lock and their own composer.json.</warning>",
			"No registry metadata", ui.Escape(strings.Join(withoutMetadata, ", ")),
			"Their composer.lock entries come from pico.lock and their own composer.json."))
	}
	if len(withoutManifest) > 0 {
		p.warn(ui.Warning("<warning>"+strings.Join(withoutManifest, ", ")+" ship no composer.json, so without a current composer.lock Pico installs them without autoload, bin or extra settings.</warning>",
			"Packages without composer.json", ui.Escape(strings.Join(withoutManifest, ", ")),
			"Without a current composer.lock, Pico installs them without autoload, bin or extra settings."))
	}
	root := p.Root.Data()
	data := p.Lock.Lock.Rebuild(entries, lock.Contents{
		Platform:          platform.Requirements(p.Root.Links(packages.Require)),
		PlatformDev:       platform.Requirements(p.Root.Links(packages.DevRequire)),
		Aliases:           root.Aliases,
		MinimumStability:  root.MinimumStability,
		StabilityFlags:    root.StabilityFlags,
		PreferStable:      root.PreferStable,
		PlatformOverrides: platformOverrides,
	})
	encoded, err := jsonfile.Encode(data, jsonfile.DefaultIndent)
	if err != nil {
		return nil, err
	}
	if rebuild {
		p.rebuiltComposerLock = []byte(encoded + "\n")
	}
	decoded, err := phpjson.DecodeString(encoded, true)
	if err != nil {
		return nil, err
	}
	return decoded.(*phpjson.Array), nil
}

// registryEntry is the lock entry the project's repositories give for exactly the locked version and
// reference, or nil when none does, such as offline or for a version the registry removed.
func (p *Project) registryEntry(locker *lock.Locker, locked lock.Locked) *phpjson.Array {
	normalized, err := version.Normalize(locked.Version)
	if err != nil {
		return nil
	}
	constraint, err := version.ParseConstraints("==" + normalized)
	if err != nil {
		return nil
	}
	found, err := p.Repos.FindPackage(strings.ToLower(locked.Name), constraint)
	if err != nil || found == nil {
		return nil
	}
	if alias, ok := found.(*packages.Alias); ok {
		found = alias.AliasOf()
	}
	data := found.Data()
	if !sameReference(data.SourceReference, locked.Source) || !sameReference(data.DistReference, locked.Dist) {
		return nil
	}
	entry, err := locker.LockEntry(found)
	if err != nil {
		return nil
	}
	return entry
}

func sameReference(reference *string, origin lock.Origin) bool {
	if origin.Type == "" {
		return true
	}
	return reference != nil && *reference == origin.Reference || reference == nil && origin.Reference == ""
}

// packageManifest reads a locked package's composer.json, fetching its dist into the store first.
func packageManifest(m *install.Manager, data *phpjson.Array) (*phpjson.Array, error) {
	pkg, err := packages.Loader{LoadOptions: true}.Load(data, packages.KindComplete)
	if err != nil {
		return nil, err
	}
	raw, err := m.Manifest(pkg)
	if err != nil || raw == nil {
		return nil, err
	}
	decoded, err := phpjson.DecodeString(string(raw), true)
	if err != nil {
		return nil, fmt.Errorf("%s's composer.json: %w", pkg.PrettyName(), err)
	}
	manifest, ok := decoded.(*phpjson.Array)
	if !ok {
		return nil, fmt.Errorf("%s's composer.json is not a JSON object", pkg.PrettyName())
	}
	return manifest, nil
}

// installedEntries maps each installed package's name and version to its installed.json data.
func (p *Project) installedEntries() (map[string]*phpjson.Array, error) {
	if p.Local == nil {
		return nil, nil
	}
	pkgs, err := p.Local.Packages()
	if err != nil {
		return nil, err
	}
	entries := map[string]*phpjson.Array{}
	for _, pkg := range pkgs {
		if _, alias := pkg.(*packages.Alias); !alias {
			entries[pkg.Name()+"@"+pkg.PrettyVersion()] = packages.Dump(pkg)
		}
	}
	return entries, nil
}
