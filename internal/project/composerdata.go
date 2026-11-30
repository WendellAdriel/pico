package project

import (
	"encoding/json"
	"errors"
	"os"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/script"
)

// composerLoader hands the bridge host the projects it builds Composer objects from.
type composerLoader struct{ p *Project }

func (l composerLoader) Composer() (*script.ComposerSource, error) {
	return l.p.composerSource(!l.p.Partial)
}

func (l composerLoader) Load(file, cwd string, full bool) (*script.ComposerSource, error) {
	if l.p.OpenProject == nil {
		return nil, errors.New("Pico cannot load " + file + " for a plugin here")
	}
	p, err := l.p.OpenProject(file, cwd, full)
	if err != nil {
		return nil, err
	}
	source, err := p.composerSource(full)
	if err != nil {
		return nil, err
	}
	// Its events run on this host, under the plugin policy of its own config, as Factory's PluginManager reads it.
	p.Host, p.GlobalProject = l.p.scriptHost, l.p.GlobalProject
	p.pluginRun = &PluginOptions{Interactive: l.p.pluginRun != nil && l.p.pluginRun.Interactive}
	source.Scripts, source.Trust = p.Scripts, p.trustPlugin
	return source, nil
}

func (l composerLoader) Config(cwd string) (*script.ComposerSource, error) {
	if l.p.CreateConfig == nil {
		return nil, errors.New("Pico cannot load the global configuration for a plugin here")
	}
	config, err := l.p.CreateConfig(cwd)
	if err != nil {
		return nil, err
	}
	data, err := configData(config)
	if err != nil {
		return nil, err
	}
	return &script.ComposerSource{Data: data}, nil
}

// composerSource is what the host builds this project's Composer object from: what Go loaded, never
// the project's files again.
func (p *Project) composerSource(full bool) (*script.ComposerSource, error) {
	data, err := configData(p.Config)
	if err != nil {
		return nil, err
	}
	manifestJSON, err := os.ReadFile(p.Paths.Composer)
	if err != nil {
		return nil, err
	}
	manifest, err := phpjson.Encode(p.Manifest, phpjson.UnescapedSlashes|phpjson.UnescapedUnicode)
	if err != nil {
		return nil, err
	}
	installed, err := p.installedData()
	if err != nil {
		return nil, err
	}
	data["file"], data["dir"], data["global"], data["full"] = p.Paths.Composer, p.Dir, p.Global, full
	data["manifest"], data["manifestJson"] = json.RawMessage(manifest), string(manifestJSON)
	data["installed"] = installed
	if p.rootVersion != nil {
		data["rootVersion"] = map[string]any{
			"version": p.rootVersion.Version, "pretty_version": p.rootVersion.PrettyVersion, "commit": nullable(p.rootVersion.Commit),
			"feature_version": nullable(p.rootVersion.FeatureVersion), "feature_pretty_version": nullable(p.rootVersion.FeaturePrettyVersion),
		}
	}
	source := &script.ComposerSource{Data: data}
	if full && p.lockEnabled() {
		source.Lock = p.composerLockData
	}
	return source, nil
}

// configData is the config as Composer's Config rebuilds it: its merges in order, and its sources.
func configData(config *composerconfig.Config) (map[string]any, error) {
	var layers []map[string]any
	for _, layer := range config.Layers() {
		encoded, err := phpjson.Encode(layer.Data, phpjson.UnescapedSlashes|phpjson.UnescapedUnicode)
		if err != nil {
			return nil, err
		}
		layers = append(layers, map[string]any{"source": layer.Source, "data": json.RawMessage(encoded)})
	}
	sources := map[string]any{"config": sourceName(config.Source), "auth": sourceName(config.AuthSource), "localAuth": sourceName(config.LocalAuthSource)}
	return map[string]any{"layers": layers, "sources": sources}, nil
}

func sourceName(source *jsonfile.ConfigSource) any {
	if source == nil {
		return nil
	}
	return source.Name()
}

func nullable(value string) any {
	if value == "" {
		return nil
	}
	return value
}

// installedData is the local repository as installed.json holds it.
func (p *Project) installedData() (map[string]any, error) {
	canonical, err := repository.CanonicalPackages(p.Local)
	if err != nil {
		return nil, err
	}
	list := make([]json.RawMessage, len(canonical))
	for i, pkg := range canonical {
		dumped := packages.Dump(pkg)
		if p.Local.RemoveRestorableHeaders != nil {
			dumped = p.Local.RemoveRestorableHeaders(pkg, dumped)
		}
		encoded, err := phpjson.Encode(dumped, phpjson.UnescapedSlashes|phpjson.UnescapedUnicode)
		if err != nil {
			return nil, err
		}
		list[i] = json.RawMessage(encoded)
	}
	data := map[string]any{"exists": !p.Local.IsFresh(), "packages": list, "dev-package-names": nonNilNames(p.Local.DevPackageNames)}
	if p.Local.DevMode != nil {
		data["dev"] = *p.Local.DevMode
	}
	return data, nil
}

func nonNilNames(names []string) []string {
	if names == nil {
		return []string{}
	}
	return names
}

// composerLockData is the composer.lock data a Locker reads: the lock this run holds, composer.lock, or
// the lock rebuilt from pico.lock. It is nil without any lock.
func (p *Project) composerLockData() (*phpjson.Array, error) {
	if p.lockData != nil && p.lockData.data != nil {
		return p.lockData.data, nil
	}
	if p.Lock.ComposerData != nil {
		return p.Lock.ComposerData, nil
	}
	if p.Lock.Source == lock.NeedsUpdate {
		return nil, nil
	}
	if p.pluginLock != nil {
		return p.pluginLock, nil
	}
	installers, err := p.CreateInstallers()
	if err != nil {
		return nil, err
	}
	// A plugin reading the lock is not an install, so the rebuild's install warnings stay quiet.
	p.quiet = true
	defer func() { p.quiet = false }()
	p.pluginLock, err = p.lockDataFromPicoLock(installers.Manager, nil, false, true, nil)
	return p.pluginLock, err
}
