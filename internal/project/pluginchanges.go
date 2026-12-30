package project

import (
	"encoding/json"
	"slices"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/script"
	"github.com/WendellAdriel/pico/internal/ui"
)

// applyPluginChanges syncs what plugins changed to Go before the engine's next step.
func (p *Project) applyPluginChanges(changes []script.Change) error {
	for _, change := range changes {
		var err error
		switch change.Kind {
		case "config":
			err = p.applyPluginConfig(change)
		case "repositories":
			err = p.applyPluginRepositories(change)
		case "installers":
			p.changeInstallers(change)
		case "root":
			err = p.applyPluginRoot(change)
		case "installed-extra":
			err = p.applyInstalledExtra(change)
		default:
			err = unsupportedChange(change.Plugin, change.Change)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// applyInstalledExtra gives an installed package the extra a plugin set, which installed.json records.
func (p *Project) applyInstalledExtra(change script.Change) error {
	value, err := decodeJSON(change.Extra)
	if err != nil {
		return err
	}
	extra, _ := value.(*phpjson.Array)
	installed, err := p.Local.Packages()
	if err != nil {
		return err
	}
	for _, pkg := range installed {
		if _, alias := pkg.(*packages.Alias); pkg.Name() == change.Package && !alias {
			pkg.Data().Extra = extra
		}
	}
	return nil
}

// changeInstallers tracks the installers plugins added or removed, so the installer cache starts over.
func (p *Project) changeInstallers(change script.Change) {
	for _, class := range change.Removed {
		if i := slices.Index(p.pluginInstallers, class); i >= 0 {
			p.pluginInstallers = slices.Delete(p.pluginInstallers, i, i+1)
		}
	}
	p.pluginInstallers = append(p.pluginInstallers, change.Installers...)
	p.installersChanged++
}

func unsupportedChange(plugin, change string) error {
	message := "The " + plugin + " plugin " + change + ". Pico cannot apply this change."
	return ui.Failure(message, ui.Escape("Pico can't apply a change from "+plugin),
		ui.Escape("The plugin "+change+"."), "Run with --no-plugins to install without plugins.").Err()
}

func decodeJSON(raw json.RawMessage) (any, error) {
	return phpjson.Decode(raw, false)
}

func (p *Project) applyPluginConfig(change script.Change) error {
	settings := phpjson.NewArray()
	keys := make([]string, 0, len(change.Config))
	for key := range change.Config {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		value, err := decodeJSON(change.Config[key])
		if err != nil {
			return err
		}
		settings.SetString(key, value)
	}
	merged := phpjson.NewArray()
	merged.SetString("config", settings)
	return p.Config.Merge(merged, "plugin "+change.Plugin)
}

func (p *Project) applyPluginRepositories(change script.Change) error {
	create := func(raw json.RawMessage) (repository.Repository, error) {
		value, err := decodeJSON(raw)
		if err != nil {
			return nil, err
		}
		config, ok := value.(*phpjson.Array)
		if !ok {
			return nil, unsupportedChange(change.Plugin, "added a repository without a configuration")
		}
		kind, _ := config.GetString("type")
		return p.Repos.CreateRepository(phpjson.ToString(kind), config, "")
	}
	for i := len(change.Prepend) - 1; i >= 0; i-- {
		repo, err := create(change.Prepend[i])
		if err != nil {
			return err
		}
		p.Repos.PrependRepository(repo)
	}
	for _, raw := range change.Append {
		repo, err := create(raw)
		if err != nil {
			return err
		}
		p.Repos.AddRepository(repo)
	}
	return nil
}

// rootLinkTypes maps composer.json link keys to the root package's link types.
var rootLinkTypes = map[string]string{
	"require": packages.Require, "require-dev": packages.DevRequire, "conflict": packages.Conflict,
	"provide": packages.Provide, "replace": packages.Replace,
}

func (p *Project) applyPluginRoot(change script.Change) error {
	root := p.Root.Data()
	for field, raw := range change.Root {
		value, err := decodeJSON(raw)
		if err != nil {
			return err
		}
		list, _ := value.(*phpjson.Array)
		if linkType, ok := rootLinkTypes[field]; ok {
			if list == nil {
				list = phpjson.NewArray()
			}
			links, err := packages.ParseLinks(root.PrettyName(), root.PrettyVersion(), linkType, list)
			if err != nil {
				return err
			}
			root.SetLinks(linkType, links)
			continue
		}
		switch field {
		case "extra":
			root.Extra = list
		case "repositories":
			root.Repositories = list
		case "suggest":
			root.Suggests = list
		case "stability-flags":
			root.StabilityFlags = list
		case "references":
			root.References = list
		case "prefer-stable":
			root.PreferStable = phpjson.Truthy(value)
		case "aliases":
			var aliases []struct {
				Package, Version, Alias string
				AliasNormalized         string `json:"alias_normalized"`
			}
			if err := json.Unmarshal(raw, &aliases); err != nil {
				return err
			}
			root.Aliases = nil
			for _, alias := range aliases {
				root.Aliases = append(root.Aliases, packages.RootAlias(alias))
			}
		case "autoload":
			root.Autoload = value
		case "autoload-dev":
			root.DevAutoload = value
		default:
			return unsupportedChange(change.Plugin, "changed the root package's "+field)
		}
	}
	return nil
}
