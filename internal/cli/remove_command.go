package cli

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/ui"
)

// runRemove is RemoveCommand::execute.
func runRemove(c *Context) error {
	in, io := c.Input, c.IO
	io.Wording = PicoWording
	applyEnvOptions(c)
	names := inputList(in.Argument("packages"))
	if len(names) == 0 && !in.OptionBool("unused") {
		return ui.Failure(`Not enough arguments (missing: "packages").`, "Name the packages to remove").WithTry("pico remove vendor/package").Err()
	}
	for i := range names {
		names[i] = strings.ToLower(names[i])
	}
	facts := c.platformProbe()
	// Composer creates the project, and loads its plugins, before remove edits composer.json.
	p, err := c.loadProject("remove", false, facts)
	if err != nil {
		return err
	}
	if in.OptionBool("unused") {
		unused, err := unusedPackages(p)
		if err != nil {
			return err
		}
		if names = append(names, unused...); len(names) == 0 {
			io.WriteError("<info>No unused packages to remove</info>")
			return nil
		}
	}

	file, path, err := c.composerFile()
	if err != nil {
		return err
	}
	jsonFile := jsonfile.New(path)
	manifest, err := jsonFile.Read()
	if err != nil {
		return err
	}
	backup, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	source := jsonfile.NewConfigSource(jsonFile, false)

	linkType, altType := "require", "require-dev"
	if in.OptionBool("dev") {
		linkType, altType = altType, linkType
	}
	if in.OptionBool("update-with-dependencies") {
		io.Notify(ui.Normal, ui.Warning(`<warning>You are using the deprecated option "update-with-dependencies". This is now default behaviour. The --no-update-with-dependencies option can be used to remove a package without its dependencies.</warning>`,
			"--update-with-dependencies does nothing", "remove already updates the package's dependencies. To keep them, use --no-update-with-dependencies."))
	}
	required := map[string]linkNames{}
	for _, section := range []string{"require", "require-dev"} {
		required[section] = requiredNames(manifest, section)
	}

	dryRun := in.OptionBool("dry-run")
	toRemove, err := removeLinks(c, source, required, names, linkType, altType, dryRun)
	if err != nil {
		return err
	}
	shown := shownManifest(c.Env, file)
	io.Emit(ui.Event{Kind: ui.EventManifestUpdated, Text: "<info>" + shown + " has been updated</info>", File: shown})
	if in.OptionBool("no-update") {
		return nil
	}

	p, err = c.reloadProject("remove", facts)
	if err != nil {
		return err
	}
	if err := c.commandEvent(p); err != nil {
		return err
	}
	if dryRun {
		withoutLinks(p.Root, toRemove)
	}
	if !dryRun {
		if err := removeAllowedPlugins(p, source, names); err != nil {
			return err
		}
	}

	opts, err := installOptions(c, p)
	if err != nil {
		return err
	}
	opts.DevMode = !in.OptionBool("update-no-dev")
	opts.StrictPsr = false
	transitive := resolve.UpdateListedWithTransitiveDepsNoRootRequire
	flags := ""
	if in.OptionBool("update-with-all-dependencies") || in.OptionBool("with-all-dependencies") {
		transitive = resolve.UpdateListedWithTransitiveDeps
		flags = " --with-all-dependencies"
	} else if in.OptionBool("no-update-with-dependencies") {
		transitive = resolve.UpdateOnlyListed
		flags = " --with-dependencies"
	}
	io.Emit(ui.Event{Kind: ui.EventRunningUpdate, Text: "<info>Running composer update " + strings.Join(names, " ") + flags + "</info>"})

	update := project.UpdateOptions{
		Install: !in.OptionBool("no-install"), AllowTransitive: transitive,
		MinimalChanges: in.OptionBool("minimal-changes") || phpjson.Truthy(configValue(p, "update-with-minimal-changes")),
	}
	// Without a lock the update cannot be partial.
	if p.IsLocked() {
		update.AllowList = names
	}
	code, err := p.Update(opts, update)
	// Pico also reverts when it stops before writing the lock on something it cannot do yet, such as scripts.
	if (err != nil && !p.Resolved()) || (err == nil && code != 0) {
		io.Notify(ui.Normal, ui.Note("\n<error>Removal failed, reverting "+file+" to its original content.</error>",
			ui.Escape(strings.TrimPrefix(file, "./")+" restored"), "The removal failed, so Pico put back what was there before."))
		if writeErr := fsutil.SafeFilePutContents(path, backup, 0o644); writeErr != nil {
			return writeErr
		}
	}
	if err != nil {
		return err
	}
	if !dryRun {
		for _, name := range names {
			found, err := p.Local.FindPackages(name, nil)
			if err != nil {
				return err
			}
			if len(found) > 0 {
				io.Notify(ui.Normal, ui.Failure("<error>Removal failed, "+name+" is still present, it may be required by another package. See `composer why "+name+"`.</error>",
					ui.Escape(name+" is still installed"), "Another package probably requires it, so it stays in vendor/.").WithTry("pico show --tree"))
				return &ExitError{Code: 2}
			}
		}
	}
	if code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}

// removeLinks takes each name out of linkType, or out of altType after a warning and, on a terminal, the
// user's yes. A name that matches no requirement exactly removes the requirements its pattern matches. A dry
// run edits nothing and returns what it would remove, by section.
func removeLinks(c *Context, source *jsonfile.ConfigSource, required map[string]linkNames, names []string, linkType, altType string, dryRun bool) (map[string][]string, error) {
	io := c.IO
	toRemove := map[string][]string{}
	remove := func(t, name string) error {
		if dryRun {
			toRemove[t] = append(toRemove[t], name)
			return nil
		}
		return source.RemoveLink(t, name)
	}
	confirmAlt := func(name string) (bool, error) {
		io.Notify(ui.Normal, ui.Warning("<warning>"+name+" could not be found in "+linkType+" but it is present in "+altType+"</warning>",
			ui.Escape(name+" is in "+altType), ui.Escape("You asked to remove it from "+linkType+", where it isn't listed.")))
		if !io.Interactive {
			return false, nil
		}
		return io.Confirm(c.Ctx, ui.Question{
			Composer: "Do you want to remove it from " + altType + " [<comment>yes</comment>]? ",
			Title:    "Remove <pico-name>" + ui.Escape(name) + "</pico-name> from " + altType + "?",
		}, true)
	}
	for _, name := range names {
		if original, ok := required[linkType].get(name); ok {
			if err := remove(linkType, original); err != nil {
				return nil, err
			}
		} else if original, ok := required[altType].get(name); ok {
			if yes, err := confirmAlt(original); err != nil {
				return nil, err
			} else if yes {
				if err := remove(altType, original); err != nil {
					return nil, err
				}
			}
		} else if matches := required[linkType].matching(name); len(matches) > 0 {
			for _, match := range matches {
				if err := remove(linkType, match); err != nil {
					return nil, err
				}
			}
		} else if matches := required[altType].matching(name); len(matches) > 0 {
			for _, match := range matches {
				if yes, err := confirmAlt(match); err != nil {
					return nil, err
				} else if yes {
					if err := remove(altType, match); err != nil {
						return nil, err
					}
				}
			}
		} else {
			io.Notify(ui.Normal, ui.Warning("<warning>"+name+" is not required in your composer.json and has not been removed</warning>",
				ui.Escape(name+" isn't in "+ui.ManifestName()), "Nothing was removed for it."))
		}
	}
	return toRemove, nil
}

// composerFile is Factory::getComposerFile, as printed, and its path from the working directory.
func (c *Context) composerFile() (file, path string, err error) {
	file, err = composerconfig.ComposerFile(composerconfig.Env(c.Env.Getenv))
	if err != nil {
		return "", "", err
	}
	path = file
	if !filepath.IsAbs(path) {
		path = filepath.Join(getwd(c.Env), path)
	}
	return file, path, nil
}

// unusedPackages lists the locked production packages that no root requirement reaches.
func unusedPackages(p *project.Project) ([]string, error) {
	if !p.IsLocked() {
		return nil, ui.Failure("A valid composer.lock file is required to run this command with --unused", "--unused needs "+ui.Escape(ui.LockName()), "Pico reads the installed packages from it.").WithTry("pico install").Err()
	}
	locked, err := p.LockedPackages(false)
	if err != nil {
		return nil, err
	}
	required := map[string]bool{}
	for _, t := range []string{packages.Require, packages.DevRequire} {
		for _, link := range p.Root.Links(t) {
			required[link.Target] = true
		}
	}
	for found := true; found; {
		found = false
		remaining := locked[:0]
		for _, pkg := range locked {
			if !requiredByName(pkg, required) {
				remaining = append(remaining, pkg)
				continue
			}
			for _, link := range pkg.Links(packages.Require) {
				required[link.Target] = true
			}
			found = true
		}
		locked = remaining
	}
	var unused []string
	for _, pkg := range locked {
		unused = append(unused, pkg.Name())
	}
	return unused, nil
}

func requiredByName(pkg packages.Interface, required map[string]bool) bool {
	for _, name := range pkg.Names(true) {
		if required[name] {
			return true
		}
	}
	return false
}

// linkNames maps each name in a require section, and its lowercase form, to the name as written. Its keys
// keep PHP's order: the names as written, then the lowercase forms that differ.
type linkNames struct {
	keys     []string
	original map[string]string
}

func requiredNames(manifest any, section string) linkNames {
	names := linkNames{original: map[string]string{}}
	links, _ := phpjson.Path(manifest, section).(*phpjson.Array)
	if links == nil {
		return names
	}
	for _, key := range links.Keys() {
		names.set(key.String(), key.String())
	}
	for _, key := range links.Keys() {
		names.set(strings.ToLower(key.String()), key.String())
	}
	return names
}

func (n *linkNames) set(key, name string) {
	if _, ok := n.original[key]; !ok {
		n.keys = append(n.keys, key)
	}
	n.original[key] = name
}

func (n linkNames) get(name string) (string, bool) {
	original, ok := n.original[name]
	return original, ok
}

// matching lists the keys a name with wildcards matches.
func (n linkNames) matching(pattern string) []string {
	filter := packages.NameToRegexp(pattern)
	var matches []string
	for _, key := range n.keys {
		if filter.MatchString(key) {
			matches = append(matches, key)
		}
	}
	return matches
}

// withoutLinks drops the requirements a dry run would remove, by composer.json section, from the root package.
func withoutLinks(root packages.Interface, toRemove map[string][]string) {
	setter, ok := root.(interface {
		SetLinks(linkType string, links packages.Links)
	})
	if !ok {
		return
	}
	for section, names := range toRemove {
		linkType := packages.Require
		if section == "require-dev" {
			linkType = packages.DevRequire
		}
		var kept packages.Links
		for _, link := range root.Links(linkType) {
			removed := false
			for _, name := range names {
				removed = removed || link.Target == name
			}
			if !removed {
				kept = append(kept, link)
			}
		}
		setter.SetLinks(linkType, kept)
	}
}

// removeAllowedPlugins drops the allow-plugins entries named exactly like a removed package, or the whole
// setting when every entry goes.
func removeAllowedPlugins(p *project.Project, source *jsonfile.ConfigSource, names []string) error {
	allow, ok := configValue(p, "allow-plugins").(*phpjson.Array)
	if !ok {
		return nil
	}
	var removed []string
	for _, key := range allow.Keys() {
		for _, name := range names {
			if key.String() == name {
				removed = append(removed, key.String())
				break
			}
		}
	}
	if len(removed) == 0 {
		return nil
	}
	if len(removed) == allow.Len() {
		return source.RemoveConfigSetting("allow-plugins")
	}
	for _, plugin := range removed {
		if err := source.RemoveConfigSetting("allow-plugins." + plugin); err != nil {
			return err
		}
	}
	return nil
}
