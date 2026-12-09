package cli

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/policy"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

var tooStrict = lazyregexp.New(`^\d+(\.\d+)?$`)

// requireRun holds RequireCommand's state between its steps.
type requireRun struct {
	c            *Context
	facts        func() (*platform.Facts, error)
	file, path   string
	lockDisplay  string
	paths        lock.Paths
	newlyCreated bool
	firstRequire bool
	// backups hold each file's contents before the command, nil for a file that did not exist.
	backups map[string][]byte
}

// runRequire is RequireCommand::execute.
func runRequire(c *Context) error {
	in, io := c.Input, c.IO
	io.Wording = PicoWording
	applyEnvOptions(c)
	// Composer's Application loads the project before the command runs, so its warnings come before this one.
	warnDeprecated := func() {
		if in.OptionBool("no-suggest") {
			io.Notify(ui.Normal, ui.Warning(`<warning>You are using the deprecated option "--no-suggest". It has no effect and will break in Composer 3.</warning>`,
				"--no-suggest does nothing", "Pico doesn't print suggestions here. The option will be removed in a future version."))
		}
	}
	args := inputList(in.Argument("packages"))

	file, path, err := c.composerFile()
	if err != nil {
		return err
	}
	r := &requireRun{c: c, file: file, path: path, paths: lock.ProjectPaths(path, composerValue(c.Env)), lockDisplay: lockFileName(file)}
	if err := r.prepareFile(warnDeprecated); err != nil {
		return err
	}
	json := jsonfile.New(path)

	if in.OptionBool("fixed") {
		if err := r.checkFixed(json, warnDeprecated); err != nil {
			return err
		}
	}

	r.facts = c.platformProbe()
	p, err := c.loadProject("require", false, r.facts)
	warnDeprecated()
	if err != nil {
		return err
	}
	discovery, err := newPackageDiscovery(c, p)
	if err != nil {
		return err
	}
	root := p.Root.Data()
	preferredStability := root.MinimumStability
	if root.PreferStable {
		preferredStability = "stable"
	}
	var pairs []string
	if len(args) == 0 && io.Interactive {
		// Without packages, Composer asks for them, searching the project's repositories.
		if io.PicksLive() {
			io.WriteHeader(ui.Header("pico", "require", strings.TrimPrefix(shownManifest(c.Env, file), "./")))
		}
		var installed []string
		if local, localErr := p.Local.Packages(); localErr == nil {
			for _, pkg := range local {
				installed = append(installed, pkg.Name())
			}
		}
		pairs, err = discovery.askRequirements(installed, preferredStability)
	} else {
		pairs, err = discovery.determineRequirements(args, preferredStability, in.OptionBool("no-update"), in.OptionBool("fixed"))
	}
	if err != nil {
		if r.newlyCreated {
			r.revert()
			return errors.New("No composer.json present in the current directory (" + file + "), this may be the cause of the following exception.\n\n" + err.Error())
		}
		return err
	}
	requirements, err := formatRequirements(pairs)
	if err != nil {
		return err
	}

	dev := in.OptionBool("dev")
	if !dev && io.Interactive {
		if dev, err = r.confirmDevKeywords(discovery, requirements); err != nil {
			return err
		}
	}

	var toGuess []string
	for i, req := range requirements {
		if req.constraint == "guess" {
			requirements[i].constraint = "*"
			toGuess = append(toGuess, req.name)
		}
	}
	for _, req := range requirements {
		if strings.ToLower(req.name) == p.Root.Name() {
			io.Notify(ui.Normal, ui.Failure(fmt.Sprintf("<error>Root package '%s' cannot require itself in its composer.json</error>", req.name),
				ui.Escape(req.name+" can't require itself"), "That's this project's own name in "+ui.Escape(ui.ManifestName())+"."))
			return &ExitError{Code: 1}
		}
		if req.constraint == "self.version" {
			continue
		}
		if _, err := version.ParseConstraints(req.constraint); err != nil {
			return err
		}
	}

	requireKey, removeKey, proceed, err := r.chooseKeys(json, requirements, dev)
	if err != nil || !proceed {
		return err
	}

	sortPackages := in.OptionBool("sort-packages") || phpjson.Truthy(configValue(p, "sort-packages"))
	r.firstRequire = r.newlyCreated
	if !r.firstRequire {
		manifest, err := json.Read()
		if err != nil {
			return err
		}
		if linkCount(manifest, "require") == 0 && linkCount(manifest, "require-dev") == 0 {
			r.firstRequire = true
		}
	}
	dryRun := in.OptionBool("dry-run")
	if !dryRun {
		if err := jsonfile.RequireLinks(json, fileRequirements(requirements), requireKey, removeKey, sortPackages); err != nil {
			return err
		}
	}
	created := "updated"
	if r.newlyCreated {
		created = "created"
	}
	shown := shownManifest(r.c.Env, file)
	io.Emit(ui.Event{Kind: ui.EventManifestUpdated, Text: "<info>" + shown + " has been " + created + "</info>", File: shown})
	if in.OptionBool("no-update") {
		return nil
	}

	if dryRun && r.newlyCreated {
		defer func() { _ = os.Remove(path) }()
	}
	p, code, err := r.update(requirements, requireKey, removeKey, args, len(toGuess) > 0)
	if err != nil {
		return err
	}
	// The guessed constraints are steps of their own on a terminal, so the audit report waits for them.
	defer p.DrawHeldAudit()
	if code == 0 && len(toGuess) > 0 {
		code, err = r.updateRequirementsAfterResolution(p, json, toGuess, requireKey, removeKey, sortPackages, dryRun, in.OptionBool("fixed"))
		if err != nil {
			return err
		}
	}
	if code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}

// prepareFile creates composer.json when there is none, backs up the files a failed require restores, and
// checks that the manifest can be read and written.
func (r *requireRun) prepareFile(warnDeprecated func()) error {
	r.newlyCreated = !fsutil.IsFile(r.path)
	if r.newlyCreated {
		if err := os.WriteFile(r.path, []byte("{\n}\n"), 0o644); err != nil { // #nosec G306 -- composer.json is not secret.
			warnDeprecated()
			r.c.IO.Notify(ui.Normal, ui.Failure("<error>"+r.file+" could not be created.</error>",
				"Can't create "+ui.Escape(r.file), "Check that you can write to this folder."))
			return &ExitError{Code: 1}
		}
		// The names were set before this file existed, when there was no project to name.
		ui.SetProjectFiles(projectFiles(r.c.Env))
	}
	if !fsutil.IsReadable(r.path) {
		warnDeprecated()
		r.c.IO.Notify(ui.Normal, ui.Failure("<error>"+r.file+" is not readable.</error>",
			"Can't read "+ui.Escape(r.file), "Check the file's permissions."))
		return &ExitError{Code: 1}
	}
	if info, err := os.Stat(r.path); err == nil && info.Size() == 0 {
		if err := fsutil.SafeFilePutContents(r.path, []byte("{\n}\n"), 0o644); err != nil {
			return err
		}
	}
	r.backups = map[string][]byte{}
	for _, backup := range []string{r.path, r.paths.ComposerLock, r.paths.PicoLock, r.paths.PicoConfig} {
		if contents, err := os.ReadFile(backup); err == nil {
			r.backups[backup] = contents
		}
	}
	if !isWritable(r.path) {
		warnDeprecated()
		r.c.IO.Notify(ui.Normal, ui.Failure("<error>"+r.file+" is not writable.</error>",
			"Can't write to "+ui.Escape(r.file), "Check the file's permissions."))
		return &ExitError{Code: 1}
	}
	return nil
}

// checkFixed refuses --fixed unless the root package is a project or the requirements are for dev.
func (r *requireRun) checkFixed(json *jsonfile.File, warnDeprecated func()) error {
	manifest, err := json.Read()
	if err != nil {
		return err
	}
	packageType := phpjson.ToString(phpjson.Path(manifest, "type"))
	if packageType == "" {
		packageType = "library"
	}
	if packageType != "project" && !r.c.Input.OptionBool("dev") {
		notice := ui.Failure(`<error>The "--fixed" option is only allowed when the root package has a "project" type or for dev dependencies to prevent possible misuses.</error>`,
			"--fixed is for projects", "Pinning exact versions in a library would block the projects that use it. --fixed works for a project, or with --dev.")
		if phpjson.Path(manifest, "type") == nil {
			notice.Composer += "\n" + `<error>If your package is not a library, you can explicitly specify the "type" by using "composer config type project".</error>`
			notice = notice.WithTry("pico config type project")
		}
		warnDeprecated()
		r.c.IO.Notify(ui.Normal, notice)
		return &ExitError{Code: 1}
	}
	return nil
}

// chooseKeys picks the section the requirements go to and the one they leave. A requirement already in the
// other section moves after a warning, or, on a terminal, after the user agrees; proceed is false when the
// user declines both moving it and running the command again.
func (r *requireRun) chooseKeys(json *jsonfile.File, requirements []requirement, dev bool) (requireKey, removeKey string, proceed bool, err error) {
	requireKey, removeKey = "require", "require-dev"
	if dev {
		requireKey, removeKey = removeKey, requireKey
	}

	byKey, err := r.packagesByRequireKey(json)
	if err != nil {
		return "", "", false, err
	}
	var inconsistent []string
	for _, entry := range byKey {
		if slices.ContainsFunc(requirements, func(req requirement) bool { return req.name == entry.name }) && entry.key != requireKey {
			inconsistent = append(inconsistent, entry.name)
		}
	}
	if len(inconsistent) > 0 {
		with := "without"
		if dev {
			with = "with"
		}
		for _, name := range inconsistent {
			r.c.IO.Notify(ui.Normal, ui.Warning(fmt.Sprintf("<warning>%s is currently present in the %s key and you ran the command %s the --dev flag, which will move it to the %s key.</warning>", name, removeKey, with, requireKey),
				ui.Escape(name+" moves to "+requireKey), ui.Escape("It's in "+removeKey+" now, and this run puts it in "+requireKey+".")))
		}
		if r.c.IO.Interactive {
			these := "this requirement"
			if len(inconsistent) > 1 {
				these = "these requirements"
			}
			move, err := r.c.IO.Confirm(r.c.Ctx, ui.Question{
				Composer: "<info>Do you want to move " + these + "?</info> [<comment>no</comment>]? ",
				Title:    "Move " + these + " to " + requireKey + "?",
			}, false)
			if err != nil {
				return "", "", false, err
			}
			if !move {
				opposite := "with"
				if dev {
					opposite = "without"
				}
				rerun, err := r.c.IO.Confirm(r.c.Ctx, ui.Question{
					Composer: "<info>Do you want to re-run the command " + opposite + " --dev?</info> [<comment>yes</comment>]? ",
					Title:    "Run it again " + opposite + " --dev?",
					Body:     "That keeps " + these + " in " + removeKey + ".",
				}, true)
				if err != nil || !rerun {
					return "", "", false, err
				}
				requireKey, removeKey = removeKey, requireKey
			}
		}
	}
	return requireKey, removeKey, true, nil
}

// usingVersion reports the constraint chosen for a package required without one.
func usingVersion(io *ui.IO, name, constraint string) {
	io.Emit(ui.Event{Kind: ui.EventVersionChosen, Text: "Using version <info>" + constraint + "</info> for <info>" + ui.Escape(name) + "</info>",
		Row: ui.PackageRow{Name: name, To: constraint}})
}

// update is RequireCommand::doUpdate.
func (r *requireRun) update(requirements []requirement, requireKey, removeKey string, args []string, holdAudit bool) (*project.Project, int, error) {
	c, in, io := r.c, r.c.Input, r.c.IO
	p, err := c.reloadProject("require", r.facts)
	if err == nil {
		err = c.commandEvent(p)
	}
	if err != nil {
		r.revert()
		return nil, 0, err
	}
	requires := phpjson.NewArray()
	for _, req := range requirements {
		requires.SetString(req.name, req.constraint)
	}
	if in.OptionBool("dry-run") {
		if err := withRequirements(p.Root, requires, requirements, requireKey, removeKey); err != nil {
			return nil, 0, err
		}
	}

	opts, err := installOptions(c, p)
	if err != nil {
		return nil, 0, err
	}
	opts.DevMode = !in.OptionBool("update-no-dev")
	opts.StrictPsr = false
	opts.HoldAudit = holdAudit
	transitive := resolve.UpdateOnlyListed
	flags := ""
	if in.OptionBool("update-with-all-dependencies") || in.OptionBool("with-all-dependencies") {
		transitive = resolve.UpdateListedWithTransitiveDeps
		flags = " --with-all-dependencies"
	} else if in.OptionBool("update-with-dependencies") || in.OptionBool("with-dependencies") {
		transitive = resolve.UpdateListedWithTransitiveDepsNoRootRequire
		flags = " --with-dependencies"
	}
	var names []string
	for _, req := range requirements {
		names = append(names, req.name)
	}
	io.Emit(ui.Event{Kind: ui.EventRunningUpdate, Text: "<info>Running composer update " + strings.Join(names, " ") + flags + "</info>"})

	update := project.UpdateOptions{
		Install: !in.OptionBool("no-install"), AllowTransitive: transitive,
		PreferStable: in.OptionBool("prefer-stable"), PreferLowest: in.OptionBool("prefer-lowest"),
		MinimalChanges: in.OptionBool("minimal-changes") || phpjson.Truthy(configValue(p, "update-with-minimal-changes")),
	}
	// A new or empty composer.json, or a project without a lock, cannot be updated partially.
	if !r.firstRequire && p.IsLocked() {
		update.AllowList = names
	}
	code, err := p.Update(opts, update)
	if err != nil {
		if !p.Resolved() {
			r.revert()
		}
		return nil, 0, err
	}
	if code != 0 && code != auditFailed {
		if code == dependencyResolutionFailed {
			for _, pair := range parseNameVersionPairs(args) {
				if !pair.hasVersion {
					io.WriteError(`You can also try re-running composer require with an explicit version constraint, e.g. "composer require ` + pair.name +
						`:*" to figure out if any version is installable, or "composer require ` + pair.name + `:^2.1" if you know which you need.`)
					break
				}
			}
		}
		r.revert()
	}
	return p, code, nil
}

// Installer::ERROR_DEPENDENCY_RESOLUTION_FAILED and ERROR_AUDIT_FAILED.
const (
	dependencyResolutionFailed = 2
	auditFailed                = 5
)

// updateRequirementsAfterResolution writes the constraint each requirement without one resolved to.
func (r *requireRun) updateRequirementsAfterResolution(p *project.Project, json *jsonfile.File, toGuess []string, requireKey, removeKey string, sortPackages, dryRun, fixed bool) (int, error) {
	io := r.c.IO
	resolved, err := p.ResolvedPackages()
	if err != nil {
		return 0, err
	}
	selector, err := resolve.NewVersionSelector(resolve.NewRepositorySet("stable", nil, nil, nil, nil, nil), nil)
	if err != nil {
		return 0, err
	}
	var guessed []jsonfile.Requirement
	for _, name := range toGuess {
		i := slices.IndexFunc(resolved, func(pkg packages.Interface) bool { return pkg.Name() == strings.ToLower(name) })
		if i < 0 {
			continue
		}
		pkg := resolved[i]
		if alias, ok := pkg.(*packages.Alias); ok {
			pkg = alias.AliasOf()
		}
		constraint := pkg.PrettyVersion()
		if !fixed {
			constraint = selector.FindRecommendedRequireVersion(pkg)
		}
		guessed = append(guessed, jsonfile.Requirement{Name: name, Constraint: constraint})
		usingVersion(io, name, constraint)

		if isFeatureBranch(constraint) {
			io.Notify(ui.Normal, ui.Warning("<warning>Version "+constraint+" looks like it may be a feature branch which is unlikely to keep working in the long run and may be in an unstable state</warning>",
				ui.Escape(constraint+" looks like a feature branch"), "Feature branches change and disappear, so this constraint may stop working."))
			if io.Interactive {
				sure, err := io.Confirm(r.c.Ctx, ui.Question{
					Composer: "Are you sure you want to use this constraint (<comment>y</comment>) or would you rather abort (<comment>n</comment>) the whole operation [<comment>y,n</comment>]? ",
					Title:    "Use <pico-name>" + ui.Escape(constraint) + "</pico-name> for <pico-name>" + ui.Escape(name) + "</pico-name>?",
					Choices:  []ui.Choice{{Key: "y", Label: "Yes, use it"}, {Key: "n", Label: "No, stop here", Note: "changes nothing"}},
				}, true)
				if err != nil {
					return 0, err
				}
				if !sure {
					r.revert()
					return 1, nil
				}
			}
		}
	}
	if dryRun {
		return 0, nil
	}
	if err := jsonfile.RequireLinks(json, guessed, requireKey, removeKey, sortPackages); err != nil {
		return 0, err
	}
	if !phpjson.Truthy(configValue(p, "lock")) {
		return 0, nil
	}
	requires := phpjson.NewArray()
	for _, req := range guessed {
		requires.SetString(req.Name, req.Constraint)
	}
	flags := packages.ExtractStabilityFlags(requires, p.Root.Data().MinimumStability, phpjson.NewArray())
	return 0, p.UpdateLockHash(flags)
}

// isFeatureBranch matches dev- versions other than the usual default branch names.
func isFeatureBranch(constraint string) bool {
	branch, ok := strings.CutPrefix(constraint, "dev-")
	return ok && !slices.Contains([]string{"main", "master", "trunk", "latest"}, branch)
}

// revert is revertComposerFile, which also restores Pico's files.
func (r *requireRun) revert() {
	io := r.c.IO
	if r.newlyCreated {
		io.Notify(ui.Normal, ui.Note("\n<error>Installation failed, deleting "+r.file+".</error>",
			ui.Escape(strings.TrimPrefix(r.file, "./")+" deleted"), "The install failed, so Pico removed the file it created."))
		_ = os.Remove(r.path)
		_ = os.Remove(r.paths.ComposerLock)
	} else {
		message := " to its "
		if r.backups[r.paths.ComposerLock] != nil {
			message = " and " + r.lockDisplay + " to their "
		}
		restored := strings.TrimPrefix(r.file, "./")
		if r.backups[r.paths.ComposerLock] != nil {
			restored += " and " + strings.TrimPrefix(r.lockDisplay, "./")
		}
		io.Notify(ui.Normal, ui.Note("\n<error>Installation failed, reverting "+r.file+message+"original content.</error>",
			ui.Escape(restored+" restored"), "The install failed, so Pico put back what was there before."))
		_ = fsutil.SafeFilePutContents(r.path, r.backups[r.path], 0o644)
		if contents := r.backups[r.paths.ComposerLock]; contents != nil {
			_ = fsutil.SafeFilePutContents(r.paths.ComposerLock, contents, 0o644)
		}
	}
	for _, path := range []string{r.paths.PicoLock, r.paths.PicoConfig} {
		if contents, ok := r.backups[path]; ok {
			_ = fsutil.SafeFilePutContents(path, contents, 0o644)
		} else {
			_ = os.Remove(path)
		}
	}
}

// confirmDevKeywords offers --dev when every new requirement is tagged as a development tool.
func (r *requireRun) confirmDevKeywords(discovery *packageDiscovery, requirements []requirement) (bool, error) {
	io := r.c.IO
	byKey, err := r.packagesByRequireKey(jsonfile.New(r.path))
	if err != nil {
		return false, err
	}
	devTags := []string{"dev", "testing", "static analysis"}
	var tagged [][]string
	for _, req := range requirements {
		if slices.ContainsFunc(byKey, func(entry requireKeyEntry) bool { return entry.name == req.name }) {
			continue
		}
		found, err := discovery.repos.FindPackages(strings.ToLower(req.name), nil)
		if err != nil {
			return false, err
		}
		pkg := mostCurrentVersion(found)
		if pkg == nil {
			continue
		}
		var keywords []string
		if list := pkg.Data().Keywords; list != nil {
			for _, keyword := range list.Values() {
				keywords = append(keywords, strings.ToLower(phpjson.ToString(keyword)))
			}
		}
		var pkgTags []string
		for _, tag := range devTags {
			if slices.Contains(keywords, tag) {
				pkgTags = append(pkgTags, tag)
			}
		}
		if len(pkgTags) > 0 {
			tagged = append(tagged, pkgTags)
		}
	}
	if len(tagged) != len(requirements) {
		return false, nil
	}
	var tags []string
	for _, pkgTags := range tagged {
		for _, tag := range pkgTags {
			if !slices.Contains(tags, tag) {
				tags = append(tags, tag)
			}
		}
	}
	plural, plural2, plural3 := "", "is", "it is"
	if len(requirements) > 1 {
		plural, plural2, plural3 = "s", "are", "they are"
	}
	io.Notify(ui.Normal, ui.Warning("<warning>The package"+plural+" you required "+plural2+" recommended to be placed in require-dev (because "+plural3+
		` tagged as "`+strings.Join(tags, `", "`)+`") but you did not use --dev.</warning>`,
		"This looks like a dev tool", ui.Escape(`Its tags ("`+strings.Join(tags, `", "`)+`") suggest it belongs in require-dev.`)))
	return io.Confirm(r.c.Ctx, ui.Question{
		Composer: "<info>Do you want to re-run the command with --dev?</> [<comment>yes</>]? ",
		Title:    "Run it again with --dev?",
		Choices:  []ui.Choice{{Key: "y", Label: "Yes", Note: "puts it in require-dev"}, {Key: "n", Label: "No", Note: "keeps it in require"}},
	}, true)
}

// mostCurrentVersion is PackageSorter::getMostCurrentVersion: the default branch, or the highest version.
func mostCurrentVersion(pkgs []packages.Interface) packages.Interface {
	if len(pkgs) == 0 {
		return nil
	}
	highest := pkgs[0]
	for _, candidate := range pkgs {
		if candidate.Data().IsDefaultBranch {
			return candidate
		}
		if version.CompareVersions(highest.Version(), candidate.Version()) < 0 {
			highest = candidate
		}
	}
	return highest
}

type requireKeyEntry struct{ name, key string }

// packagesByRequireKey maps each name in composer.json's require sections to its section, as
// getPackagesByRequireKey's array_merge does: a name in both keeps its require position with require-dev.
func (r *requireRun) packagesByRequireKey(json *jsonfile.File) ([]requireKeyEntry, error) {
	manifest, err := json.Read()
	if err != nil {
		return nil, err
	}
	var entries []requireKeyEntry
	for _, key := range []string{"require", "require-dev"} {
		links, _ := phpjson.Path(manifest, key).(*phpjson.Array)
		if links == nil {
			continue
		}
		for _, name := range links.Keys() {
			if i := slices.IndexFunc(entries, func(entry requireKeyEntry) bool { return entry.name == name.String() }); i >= 0 {
				entries[i].key = key
				continue
			}
			entries = append(entries, requireKeyEntry{name.String(), key})
		}
	}
	return entries, nil
}

func linkCount(manifest any, key string) int {
	if links, ok := phpjson.Path(manifest, key).(*phpjson.Array); ok {
		return links.Len()
	}
	return 0
}

func fileRequirements(requirements []requirement) []jsonfile.Requirement {
	converted := make([]jsonfile.Requirement, len(requirements))
	for i, req := range requirements {
		converted[i] = jsonfile.Requirement{Name: req.name, Constraint: req.constraint}
	}
	return converted
}

// withRequirements adds a dry run's requirements to the root package, which loaded without them.
func withRequirements(root packages.Interface, requires *phpjson.Array, requirements []requirement, requireKey, removeKey string) error {
	setter, ok := root.(interface {
		SetLinks(linkType string, links packages.Links)
	})
	if !ok {
		return nil
	}
	linkTypes := map[string]string{"require": packages.Require, "require-dev": packages.DevRequire}
	newLinks, err := packages.ParseLinks(root.Name(), root.PrettyVersion(), linkTypes[requireKey], requires)
	if err != nil {
		return err
	}
	links := slices.Clone(root.Links(linkTypes[requireKey]))
	for _, link := range newLinks {
		links = links.Set(link)
	}
	setter.SetLinks(linkTypes[requireKey], links)
	kept := slices.DeleteFunc(slices.Clone(root.Links(linkTypes[removeKey])), func(link *packages.Link) bool {
		return slices.ContainsFunc(requirements, func(req requirement) bool { return req.name == link.Target })
	})
	setter.SetLinks(linkTypes[removeKey], kept)

	data := root.Data()
	data.References = packages.ExtractReferences(requires, data.References)
	data.StabilityFlags = packages.ExtractStabilityFlags(requires, data.MinimumStability, data.StabilityFlags)
	return nil
}

// lockFileName is Factory::getLockFile for the composer.json name as printed.
func lockFileName(file string) string {
	if strings.HasSuffix(file, ".json") {
		return strings.TrimSuffix(file, "json") + "lock"
	}
	return file + ".lock"
}

// isWritable tries to open the file for writing, as is_writable cannot be trusted on network mounts.
func isWritable(path string) bool {
	f, err := os.OpenFile(path, os.O_WRONLY, 0) // #nosec G304 -- the project's own composer.json.
	if err != nil {
		return false
	}
	return f.Close() == nil
}

// packageDiscovery is the part of PackageDiscoveryTrait that require uses without prompts.
type packageDiscovery struct {
	c            *Context
	p            *project.Project
	platformRepo *repository.Platform
	repos        *repository.Composite
	set          *resolve.RepositorySet
	selector     *resolve.VersionSelector
	filter       platform.Filter
	// minimumStability is the project's, or the one init asked for. p is nil for init.
	minimumStability string
}

func newPackageDiscovery(c *Context, p *project.Project) (*packageDiscovery, error) {
	platformRepo, phpRelease, err := p.PlatformRepository()
	if err != nil {
		return nil, err
	}
	repos := repository.NewComposite(append([]repository.Repository{platformRepo}, p.Repos.Repositories()...)...)
	set := resolve.NewRepositorySet(p.Root.Data().MinimumStability, nil, nil, nil, nil, nil)
	if err := set.AddRepository(repos); err != nil {
		return nil, err
	}
	selector, err := resolve.NewVersionSelector(set, platformRepo)
	if err != nil {
		return nil, err
	}
	selector.PHPVersion = phpRelease
	// getBlockingCooldownPolicy: the cooldown applies to the pick when the update would block on it.
	in := c.Input
	config, err := p.PolicyConfig(in.OptionBool("no-blocking") || in.OptionBool("no-security-blocking"), in.OptionBool("no-cooldown"))
	if err != nil {
		return nil, err
	}
	if config.Enabled && config.Cooldown.ShouldBlock(policy.ScopeUpdate) {
		selector.Cooldown = &config.Cooldown
	}
	return &packageDiscovery{c: c, p: p, platformRepo: platformRepo, repos: repos, set: set, selector: selector, filter: platformFilter(c.Input),
		minimumStability: p.Root.Data().MinimumStability}, nil
}

// determineRequirements gives each requirement as "name constraint". Without a constraint it is the
// recommended one with useBestVersion, or "guess" for the update to settle.
func (d *packageDiscovery) determineRequirements(requires []string, preferredStability string, useBestVersion, fixed bool) ([]string, error) {
	io := d.c.IO
	for _, req := range requires {
		if strings.ToLower(req) == "as" {
			return nil, ui.Failure(fmt.Sprintf(`Cannot use "%s" as a separate argument. Quote the inline alias as one argument, e.g. "vendor/package:dev-main as 1.2.x-dev".`, req), "Quote the inline alias", "Pass the package, version and alias as one argument.").WithTry("pico require \"vendor/package:dev-main as 1.2.x-dev\"").Err()
		}
	}
	var result []string
	for _, req := range parseNameVersionPairs(requires) {
		if req.hasVersion && tooStrict.MatchString(req.version) {
			io.Notify(ui.Normal, ui.Warning(`<warning>The "`+req.version+`" constraint for "`+req.name+`" appears too strict and will likely not match what you want. See https://getcomposer.org/constraints</warning>`,
				ui.Escape(req.name+" "+req.version+" is very strict"), "It likely matches less than you expect. https://getcomposer.org/constraints"))
		}
		if !req.hasVersion {
			name, constraint, err := d.findBestVersionAndName(req.name, preferredStability, fixed)
			if err != nil {
				return nil, err
			}
			req.name = name
			if useBestVersion {
				req.version = constraint
				usingVersion(io, name, constraint)
			} else {
				req.version = "guess"
			}
		}
		result = append(result, req.name+" "+req.version)
	}
	return result, nil
}

// findBestVersionAndName is findBestVersionAndNameForPackage, with Composer's diagnostics when nothing fits.
func (d *packageDiscovery) findBestVersionAndName(name, preferredStability string, fixed bool) (string, string, error) {
	io, s := d.c.IO, d.selector
	pkg, err := s.FindBestCandidate(name, "", preferredStability, d.filter, 0, io)
	if err != nil {
		return "", "", err
	}
	if pkg != nil {
		if fixed {
			return pkg.PrettyName(), pkg.PrettyVersion(), nil
		}
		return pkg.PrettyName(), s.FindRecommendedRequireVersion(pkg), nil
	}

	// Platform packages only exist in the local platform's version, so an ignored one is taken on trust.
	if d.filter.IsIgnored(name) {
		return name, "*", nil
	}
	providers, err := d.set.Providers(name)
	if err != nil {
		return "", "", err
	}
	if len(providers) > 0 {
		constraint := "*"
		if io.Interactive {
			answer, err := io.Ask(d.c.Ctx, ui.Question{
				Composer: `Package "<info>` + name + `</info>" does not exist but is provided by ` + strconv.Itoa(len(providers)) + ` packages. Which version constraint would you like to use? [<info>*</info>] `,
				Title:    "Which constraint for <pico-name>" + ui.Escape(name) + "</pico-name>?",
				Body:     "No package has this name, but " + strconv.Itoa(len(providers)) + " packages provide it.",
			}, "*")
			if err != nil {
				return "", "", err
			}
			if _, err := version.ParseConstraints(answer); err != nil {
				return "", "", err
			}
			constraint = answer
		}
		return name, constraint, nil
	}

	// The diagnostics below ask what would match with a constraint relaxed, which the cooldown must not hide.
	s = d.selector.WithoutCooldown()
	if cooldown := d.selector.Cooldown; cooldown != nil {
		candidate, err := s.FindBestCandidate(name, "", preferredStability, d.filter, 0, nil)
		if err != nil {
			return "", "", err
		}
		if candidate != nil {
			wait, available := "", ""
			if withheld := d.selector.FirstClearingWithheld(); withheld != nil {
				available = cooldown.TimeUntilAvailable(withheld.ReleaseDate, time.Now(), false)
				wait = " (version " + withheld.Package.PrettyVersion() + " becomes available in " + available + ")"
			}
			body := []string{"Every version Pico could pick was published too recently."}
			if available != "" {
				body = append(body, ui.Escape("The first one becomes available in "+available+"."))
			}
			return "", "", ui.Failure(fmt.Sprintf(`All versions of package %s are still in the cooldown period configured in "policy.cooldown"%s. `, name, wait)+resolve.CooldownRemedy,
				ui.Escape("Every version of "+name+" is in the cooldown"), body...).
				WithTry(ui.Escape("pico require "+name+" --no-cooldown") + " <pico-muted>for a one-off bypass</pico-muted>").Err()
		}
	}

	minimumStability := d.minimumStability
	if !d.filter.IgnoresAll() {
		candidate, err := s.FindBestCandidate(name, "", preferredStability, platform.IgnoreAll(), 0, nil)
		if err != nil {
			return "", "", err
		}
		if candidate != nil {
			return "", "", ui.Failure("Package "+name+" has requirements incompatible with your PHP version, PHP extensions and Composer version"+d.platformDetails(candidate), ui.Escape(name+" doesn't fit this platform"), append([]string{"Pico found it, but no version works with this PHP, its extensions and the plugin and runtime APIs:"}, bulletLines(d.platformDetails(candidate))...)...).WithTry("<pico-muted>pass</pico-muted> --ignore-platform-reqs <pico-muted>to skip the check</pico-muted>").Err()
		}
	}
	if candidate, err := s.FindBestCandidate(name, "", preferredStability, d.filter, resolve.AllowUnacceptableStabilities, nil); err != nil {
		return "", "", err
	} else if candidate != nil {
		shadowed, err := s.FindBestCandidate(name, "", preferredStability, d.filter, resolve.AllowShadowedRepositories, nil)
		if err != nil {
			return "", "", err
		}
		if shadowed != nil {
			return "", "", ui.Failure("Package "+name+" exists in "+repoName(shadowed)+" and "+repoName(candidate)+
				" which has a higher repository priority. The packages from the higher priority repository do not match your minimum-stability and are therefore not installable. That repository is canonical so the lower priority repo's packages are not installable. See https://getcomposer.org/repoprio for details and assistance.", ui.Escape(name+" is blocked by a higher-priority repository"), ui.Escape(repoName(shadowed)+" has it, but "+repoName(candidate)+" comes first and its versions don't fit your minimum-stability."), "See https://getcomposer.org/repoprio.").Err()
		}
		return "", "", ui.Failure("Could not find a version of package "+name+" matching your minimum-stability ("+minimumStability+
			"). Require it with an explicit version constraint allowing its desired stability.", ui.Escape("No version of "+name+" is stable enough"), ui.Escape("Your minimum-stability is "+minimumStability+".")).WithTry(ui.Escape("pico require "+name+":@dev") + " <pico-muted>allows a less stable version</pico-muted>").Err()
	}
	if !d.filter.IgnoresAll() {
		candidate, err := s.FindBestCandidate(name, "", preferredStability, platform.IgnoreAll(), resolve.AllowUnacceptableStabilities, nil)
		if err != nil {
			return "", "", err
		}
		if candidate != nil {
			additional := ""
			if stable, err := s.FindBestCandidate(name, "", preferredStability, platform.IgnoreAll(), 0, nil); err != nil {
				return "", "", err
			} else if stable == nil {
				additional = "\n\nAdditionally, the package was only found with a stability of \"" + candidate.Stability() + "\" while your minimum stability is \"" + minimumStability + "\"."
			}
			return "", "", ui.Failure("Could not find package "+name+" in any version matching your PHP version, PHP extensions and Composer version"+d.platformDetails(candidate)+additional, ui.Escape(name+" doesn't fit this platform"), append([]string{"No version works with this PHP, its extensions and the plugin and runtime APIs:"}, bulletLines(d.platformDetails(candidate)+additional)...)...).WithTry("<pico-muted>pass</pico-muted> --ignore-platform-reqs <pico-muted>to skip the check</pico-muted>").Err()
		}
	}

	similar, err := d.findSimilar(name)
	if err != nil {
		return "", "", err
	}
	if len(similar) > 0 {
		if slices.Contains(similar, name) {
			return "", "", ui.Failure("Could not find package "+name+". It was however found via repository search, which indicates a consistency issue with the repository.", ui.Escape("Can't find "+name), "The repository's search lists it, but its metadata doesn't. The repository may be out of sync.").Err()
		}
		if d.c.IO.Interactive {
			picked, err := d.pickSimilar(name, similar)
			if err != nil {
				return "", "", err
			}
			return d.findBestVersionAndName(picked, preferredStability, fixed)
		}
		these := "this"
		if len(similar) > 1 {
			these = "one of these"
		}
		return "", "", ui.Failure("Could not find package "+name+".\n\nDid you mean "+these+"?\n    "+strings.Join(similar, "\n    "), ui.Escape("Can't find "+name), "Check the spelling.").WithTry(requireTries(similar)...).Err()
	}
	return "", "", ui.Failure("Could not find a matching version of package "+name+". Check the package spelling, your version constraint and that the package is available in a stability which matches your minimum-stability ("+minimumStability+").", ui.Escape("Can't find "+name), ui.Escape("Check the spelling, the version constraint and your minimum-stability ("+minimumStability+").")).Err()
}

func repoName(pkg packages.Interface) string {
	if repo := pkg.Repository(); repo != nil {
		return repo.Name()
	}
	return ""
}

// pickSimilar asks which similar name was meant, as Composer's one-attempt select does: a listed number or
// name picks it, and anything else, an empty answer too, fails.
func (d *packageDiscovery) pickSimilar(name string, similar []string) (string, error) {
	width := len(strconv.Itoa(len(similar) - 1))
	lead := []string{composerTagged("error", "Could not find package "+ui.Escape(name)+"."), "Pick one of these or leave empty to abort:"}
	choices := make([]ui.Choice, len(similar))
	for i, candidate := range similar {
		lead = append(lead, fmt.Sprintf("  [<comment>%-*d</comment>] %s", width, i, ui.Escape(candidate)))
		choices[i] = ui.Choice{Key: strconv.Itoa(i), Label: ui.Escape(candidate)}
	}
	answer, err := d.c.IO.Choose(d.c.Ctx, ui.Question{Lead: strings.Join(lead, "\n"), Composer: " > ",
		Title: ui.Escape("Can't find " + name + ". Did you mean one of these?"), Choices: choices}, "")
	if err != nil {
		return "", err
	}
	answer = strings.TrimSpace(answer)
	if i, err := strconv.Atoi(answer); err == nil && i >= 0 && i < len(similar) && strconv.Itoa(i) == answer {
		return similar[i], nil
	}
	if slices.Contains(similar, answer) {
		return answer, nil
	}
	return "", ui.Failure(`Value "`+answer+`" is invalid`, ui.Escape("Pico didn't require "+name),
		"No package was picked, so "+ui.Escape(ui.ManifestName())+" is unchanged.").Err()
}

// findSimilar lists up to five names from a repository search, closest first, leaving out installed ones.
func (d *packageDiscovery) findSimilar(name string) ([]string, error) {
	results, err := d.repos.Search(name, repository.SearchFulltext, nil)
	if err != nil {
		// Search errors only mean there is nothing to suggest.
		return nil, nil //nolint:nilerr
	}
	type scored struct {
		name     string
		distance int
	}
	var similar []scored
	for _, result := range results {
		var installed packages.Interface
		if d.p != nil {
			if installed, err = d.p.Local.FindPackage(result.Name, nil); err != nil {
				return nil, err
			}
		}
		if installed != nil || slices.ContainsFunc(similar, func(s scored) bool { return s.name == result.Name }) {
			continue
		}
		similar = append(similar, scored{result.Name, levenshtein(name, result.Name)})
	}
	slices.SortStableFunc(similar, func(a, b scored) int { return cmp.Compare(a.distance, b.distance) })
	var names []string
	for _, s := range similar[:min(5, len(similar))] {
		names = append(names, s.name)
	}
	return names, nil
}

// platformDetails is getPlatformExceptionDetails: why the platform rules out a candidate.
func (d *packageDiscovery) platformDetails(candidate packages.Interface) string {
	var details []string
	for _, link := range candidate.Links(packages.Require) {
		if !packages.IsPlatformPackage(link.Target) {
			continue
		}
		prefix := candidate.PrettyName() + " " + candidate.PrettyVersion() + " requires " + link.Target + " " + link.PrettyConstraint
		installed, _ := d.platformRepo.FindPackage(link.Target, nil)
		if installed == nil {
			if d.platformRepo.Platform().IsDisabled(link.Target) {
				details = append(details, prefix+` but it is disabled by your platform config. Enable it again with "composer config platform.`+link.Target+` --unset".`)
			} else {
				details = append(details, prefix+" but it is not present.")
			}
			continue
		}
		if !link.Constraint.Matches(version.NewSingle(version.OpEQ, installed.Version())) {
			installedVersion := installed.PrettyVersion()
			data := installed.Data()
			if data.Extra != nil && data.Extra.Has("config.platform") && data.Description != nil {
				installedVersion += " (" + *data.Description + ")"
			}
			details = append(details, prefix+" which does not match your installed version "+installedVersion+".")
		}
	}
	if len(details) == 0 {
		return ""
	}
	return ":\n  - " + strings.Join(details, "\n  - ")
}

// bulletLines turns platformDetails' list into card lines.
func bulletLines(details string) []string {
	var lines []string
	for line := range strings.SplitSeq(strings.TrimPrefix(details, ":"), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, ui.Escape(strings.Replace(line, "- ", "• ", 1)))
		}
	}
	return lines
}

// requireTries suggests requiring each similar name.
func requireTries(names []string) []string {
	tries := make([]string, len(names))
	for i, name := range names {
		tries[i] = ui.Escape("pico require " + name)
	}
	return tries
}
