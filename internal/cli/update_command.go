package cli

import (
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

var (
	requirementShorthand = lazyregexp.New(`\S+[ =:]\S+`)
	requirementName      = lazyregexp.New(`^([^ =:]+)[ =:].*$`)
	patchVersion         = lazyregexp.New(`^(\d+\.\d+\.\d+)`)
)

// runUpdate is UpdateCommand::execute.
func runUpdate(c *Context) error {
	in, io := c.Input, c.IO
	io.Wording = PicoWording
	applyEnvOptions(c)
	if in.OptionBool("dev") {
		io.Notify(ui.Normal, ui.Warning(`<warning>You are using the deprecated option "--dev". It has no effect and will break in Composer 3.</warning>`,
			"--dev does nothing", "Dev packages update by default. The option will be removed in a future version."))
	}
	if in.OptionBool("no-suggest") {
		io.Notify(ui.Normal, ui.Warning(`<warning>You are using the deprecated option "--no-suggest". It has no effect and will break in Composer 3.</warning>`,
			"--no-suggest does nothing", "Pico doesn't print suggestions here. The option will be removed in a future version."))
	}
	if in.OptionBool("interactive") {
		return ui.Failure("Pico cannot select packages interactively yet. List the packages to update instead of using --interactive.", "Pico can't pick packages interactively yet", "List the packages to update instead of using --interactive.").Err()
	}

	facts := project.StartPlatformProbe(c.Ctx, environOf(c.Env), c.Env.Getenv)
	p, err := c.loadProject("update", false, facts)
	if err != nil {
		return err
	}
	if err := c.commandEvent(p); err != nil {
		return err
	}

	names := inputList(in.Argument("packages"))
	reqs, err := formatRequirements(inputList(in.Option("with")))
	if err != nil {
		return err
	}
	// --with shorthands in the package list, such as foo/bar:1.0.0.
	var shorthands []string
	for _, name := range names {
		if requirementShorthand.MatchString(name) {
			shorthands = append(shorthands, name)
		}
	}
	fromNames, err := formatRequirements(shorthands)
	if err != nil {
		return err
	}
	for _, req := range fromNames {
		reqs = setRequirement(reqs, req)
	}
	for _, shorthand := range shorthands {
		names[slices.Index(names, shorthand)] = requirementName.ReplaceAllString(shorthand, "$1")
	}

	root := p.Root.Data()
	requires := phpjson.NewArray()
	for _, req := range reqs {
		requires.SetString(req.name, req.constraint)
	}
	root.References = packages.ExtractReferences(requires, root.References)
	root.StabilityFlags = packages.ExtractStabilityFlags(requires, root.MinimumStability, root.StabilityFlags)

	temporary, code, err := temporaryConstraints(c, p, reqs)
	if err != nil || code != 0 {
		if code != 0 {
			return &ExitError{Code: code}
		}
		return err
	}
	if in.OptionBool("patch-only") {
		if temporary, err = patchOnlyConstraints(p, temporary); err != nil {
			return err
		}
	}
	if in.OptionBool("root-reqs") {
		var rootNames []string
		for _, link := range p.Root.Links(packages.Require) {
			rootNames = append(rootNames, link.Target)
		}
		if !in.OptionBool("no-dev") {
			for _, link := range p.Root.Links(packages.DevRequire) {
				rootNames = append(rootNames, link.Target)
			}
		}
		if len(names) > 0 {
			names = slices.DeleteFunc(names, func(name string) bool { return !slices.Contains(rootNames, name) })
		} else {
			names = rootNames
		}
	}

	// lock, nothing and mirrors are not package names: they update the lock's metadata only.
	filtered := slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		return name == "lock" || name == "nothing" || name == "mirrors"
	})
	updateMirrors := in.OptionBool("lock") || len(filtered) != len(names)
	if updateMirrors && len(filtered) > 0 {
		io.Notify(ui.Normal, ui.Failure("<error>You cannot simultaneously update only a selection of packages and regenerate the lock file metadata.</error>",
			"Packages and lock metadata update separately", "Update the packages first, then refresh the lock metadata on its own.").WithTry("pico update --lock"))
		return &ExitError{Code: -1}
	}

	opts, err := installOptions(c, p)
	if err != nil {
		return err
	}
	transitive := resolve.UpdateOnlyListed
	if in.OptionBool("with-all-dependencies") {
		transitive = resolve.UpdateListedWithTransitiveDeps
	} else if in.OptionBool("with-dependencies") {
		transitive = resolve.UpdateListedWithTransitiveDepsNoRootRequire
	}
	code, err = p.Update(opts, project.UpdateOptions{
		Install: !in.OptionBool("no-install"), AllowList: filtered, AllowTransitive: transitive, UpdateMirrors: updateMirrors,
		PreferStable: in.OptionBool("prefer-stable"), PreferLowest: in.OptionBool("prefer-lowest"),
		MinimalChanges:       in.OptionBool("minimal-changes") || phpjson.Truthy(configValue(p, "update-with-minimal-changes")),
		TemporaryConstraints: temporary,
	})
	if err != nil {
		return err
	}
	if code != 0 {
		return &ExitError{Code: code}
	}
	if in.OptionBool("lock") {
		return nil
	}
	return bumpAfterUpdate(c, p)
}

// bumpAfterUpdate runs bump on the packages the update installed or updated when --bump-after-update or
// the bump-after-update setting asks for it: dev and no-dev keep to one section, any other value bumps both.
func bumpAfterUpdate(c *Context, p *project.Project) error {
	mode, given := c.Input.options["bump-after-update"]
	if !given || mode == false {
		mode = configValue(p, "bump-after-update")
	}
	updated := p.UpdatedPackages()
	if mode == false || len(updated) == 0 {
		return nil
	}
	if !drawsReports(c.IO) {
		c.IO.WriteError("<info>Bumping dependencies</info>")
	} else if view, ok := c.IO.View.(interface{ Flush() }); ok {
		// The update's lines print first, under its header, then the bump draws below them as bump does
		// on its own, and the update's summary closes the run.
		view.Flush()
		resume := c.IO.Pause()
		c.IO.View = nil
		defer func() {
			c.IO.View = view.(ui.View)
			resume()
		}()
	}
	return bump(c, p, bumpRun{devOnly: mode == "dev", noDevOnly: mode == "no-dev", dryRun: c.Input.OptionBool("dry-run"),
		filter: updated, devHint: "--bump-after-update=dev"})
}

func configValue(p *project.Project, key string) any {
	value, _ := p.Config.Get(key, 0)
	return value
}

// requirement is one entry of formatRequirements' name => constraint map.
type requirement struct{ name, constraint string }

// setRequirement replaces the requirement with the same name in place, or appends it, as a PHP array does.
func setRequirement(reqs []requirement, req requirement) []requirement {
	for i, existing := range reqs {
		if existing.name == req.name {
			reqs[i] = req
			return reqs
		}
	}
	return append(reqs, req)
}

// formatRequirements is BaseCommand::formatRequirements: name and constraint pairs, each needing a constraint.
func formatRequirements(pairs []string) ([]requirement, error) {
	var reqs []requirement
	for _, pair := range parseNameVersionPairs(pairs) {
		if !pair.hasVersion {
			return nil, ui.Failure("Option "+pair.name+" is missing a version constraint, use e.g. "+pair.name+":^1.0", ui.Escape(pair.name+" needs a version constraint"), ui.Escape("For example "+pair.name+":^1.0.")).Err()
		}
		reqs = setRequirement(reqs, requirement{pair.name, pair.version})
	}
	return reqs, nil
}

type nameVersion struct {
	name, version string
	hasVersion    bool
}

var (
	pairSeparator = lazyregexp.New(`^([^=: ]+)[=: ](.*)$`)
	nameWildcard  = lazyregexp.New(`(?i)(?:[a-z0-9_/-]\*|\*[a-z0-9_/-])`)
)

// parseNameVersionPairs is VersionParser::parseNameVersionPairs: "name:constraint", "name=constraint",
// "name constraint", or a name followed by its constraint as the next item.
func parseNameVersionPairs(pairs []string) []nameVersion {
	var result []nameVersion
	for i := 0; i < len(pairs); i++ {
		pair := pairSeparator.ReplaceAllString(strings.Trim(pairs[i], phpTrimSet), "$1 $2")
		if !strings.Contains(pair, " ") && i+1 < len(pairs) && !strings.Contains(pairs[i+1], "/") &&
			!nameWildcard.MatchString(pairs[i+1]) && !packages.IsPlatformPackage(pairs[i+1]) {
			pair += " " + pairs[i+1]
			i++
		}
		if name, constraint, ok := strings.Cut(pair, " "); ok && name != "" {
			result = append(result, nameVersion{name, constraint, true})
		} else {
			result = append(result, nameVersion{name: pair})
		}
	}
	return result
}

// phpTrimSet is what PHP's trim removes by default.
const phpTrimSet = " \t\n\r\x00\x0B"

// temporaryConstraints parses --with constraints. A wildcard name applies to each root requirement it
// matches. Each constraint must overlap the root requirement it narrows, or the update fails with code 1.
func temporaryConstraints(c *Context, p *project.Project, reqs []requirement) ([]resolve.Requirement, int, error) {
	rootRequirements := packages.Links{}
	for _, link := range p.Root.Links(packages.Require) {
		rootRequirements = rootRequirements.Set(link)
	}
	for _, link := range p.Root.Links(packages.DevRequire) {
		rootRequirements = rootRequirements.Set(link)
	}
	var temporary []resolve.Requirement
	set := func(name string, constraint version.Constraint) {
		for i := range temporary {
			if temporary[i].Name == name {
				temporary[i].Constraint = constraint
				return
			}
		}
		temporary = append(temporary, resolve.Requirement{Name: name, Constraint: constraint})
	}
	for _, req := range reqs {
		name := strings.ToLower(req.name)
		parsed, err := version.ParseConstraints(req.constraint)
		if err != nil {
			return nil, 0, err
		}
		if strings.Contains(name, "*") {
			filter := packages.NameToRegexp(name)
			for _, link := range rootRequirements {
				if !filter.MatchString(link.Target) {
					continue
				}
				set(link.Target, parsed)
				if !version.HaveIntersections(parsed, link.Constraint) {
					c.IO.Notify(ui.Normal, temporaryConstraintNotice(`<error>The temporary constraint "`+req.constraint+`" for "`+name+`" matching "`+link.Target+
						`" must be a subset of the constraint in your composer.json (`+link.PrettyConstraint+`)</error>`, link.Target, req.constraint, link.PrettyConstraint))
					return nil, 1, nil
				}
			}
			continue
		}
		set(name, parsed)
		for _, link := range rootRequirements {
			if link.Target == name && !version.HaveIntersections(parsed, link.Constraint) {
				notice := temporaryConstraintNotice(`<error>The temporary constraint "`+req.constraint+`" for "`+name+
					`" must be a subset of the constraint in your composer.json (`+link.PrettyConstraint+`)</error>`, name, req.constraint, link.PrettyConstraint)
				c.IO.Notify(ui.Normal, notice.WithTry(ui.Escape("pico require "+name), ui.Escape("pico require "+name+":"+req.constraint)))
				if !c.IO.DrawsCards() {
					c.IO.Write("<info>Run `pico require " + name + "` or `pico require " + name + ":" + req.constraint + "` instead to replace the constraint</info>")
				}
				return nil, 1, nil
			}
		}
	}
	return temporary, 0, nil
}

// patchOnlyConstraints narrows each locked non-dev version to its patch releases, on top of any --with
// constraint for the same package.
func patchOnlyConstraints(p *project.Project, temporary []resolve.Requirement) ([]resolve.Requirement, error) {
	if p.Lock.Source == lock.NeedsUpdate {
		return nil, ui.Failure("patch-only can only be used with a lock file present", "--patch-only needs a lock file").WithTry("pico update").Err()
	}
	for _, locked := range p.Lock.Lock.Packages {
		normalized, err := version.Normalize(locked.Version)
		if err != nil || version.ParseStability(normalized) == "dev" {
			continue
		}
		m := patchVersion.FindStringSubmatch(normalized)
		if m == nil {
			continue
		}
		constraint, err := version.ParseConstraints("~" + m[1])
		if err != nil {
			return nil, err
		}
		name := strings.ToLower(locked.Name)
		i := slices.IndexFunc(temporary, func(r resolve.Requirement) bool { return r.Name == name })
		if i < 0 {
			temporary = append(temporary, resolve.Requirement{Name: name, Constraint: constraint})
			continue
		}
		temporary[i].Constraint = version.Create([]version.Constraint{temporary[i].Constraint, constraint}, true)
	}
	return temporary, nil
}

// temporaryConstraintNotice reports a --with constraint outside the one in composer.json.
func temporaryConstraintNotice(composer, name, constraint, inManifest string) ui.Notice {
	return ui.Failure(composer, ui.Escape(name+" "+constraint+" is outside "+ui.ManifestName()+"'s "+inManifest),
		"A constraint given with --with can only narrow the one in "+ui.Escape(ui.ManifestName())+".")
}
