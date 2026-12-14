package packages

import (
	"errors"
	"fmt"
	"strings"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// RootLoader is Composer's RootPackageLoader: it loads composer.json as the root package, finding its
// version from COMPOSER_ROOT_VERSION or the VCS checkout when composer.json has none.
type RootLoader struct {
	Env composerconfig.Env
	// Guess finds the version of the checkout at Dir. Nil skips guessing.
	Guess func(config *phpjson.Array, dir string) (*VersionData, error)
	Dir   string
	// Warn shows a warning to the user. Nil drops it.
	Warn func(ui.Notice)
	// Repositories is the configured repositories list, Config::getRepositories.
	Repositories *phpjson.Array
}

// Load creates the root package, or its alias when composer.json aliases its own branch.
func (r RootLoader) Load(config *phpjson.Array) (Interface, error) {
	config = config.Clone()
	if !config.Isset("name") {
		config.SetString("name", "__root__")
	} else if err := NamingError(phpjson.ToString(config.Value("name")), false); err != "" {
		return nil, errors.New("Your package name " + err)
	}
	name := phpjson.ToString(config.Value("name"))

	autoVersioned := false
	if !config.Isset("version") {
		commit := ""
		if v, _ := r.Env.Get("COMPOSER_ROOT_VERSION"); phpjson.Truthy(v) {
			config.SetString("version", RootVersionFromEnv(v))
		} else if r.Guess != nil {
			guessed, err := r.Guess(config, r.Dir)
			if err != nil {
				return nil, err
			}
			if guessed != nil {
				config.SetString("version", guessed.PrettyVersion)
				config.SetString("version_normalized", guessed.Version)
				commit = guessed.Commit
			}
		}
		if !config.Isset("version") {
			if r.Warn != nil && name != "__root__" && config.Value("type") != "project" {
				r.Warn(ui.Warning(fmt.Sprintf("<warning>Composer could not detect the root package (%s) version, defaulting to '1.0.0'. See https://getcomposer.org/root-version</warning>", name),
					ui.Escape(name+" has no version"), "Pico uses 1.0.0. Set a version in "+ui.Escape(ui.ManifestName())+" or COMPOSER_ROOT_VERSION to choose one."))
			}
			config.SetString("version", "1.0.0")
			autoVersioned = true
		}
		if phpjson.Truthy(commit) {
			for _, key := range []string{"source", "dist"} {
				ref := phpjson.NewArray()
				ref.SetString("type", "")
				ref.SetString("url", "")
				ref.SetString("reference", commit)
				config.SetString(key, ref)
			}
		}
	}

	pkg, err := Loader{}.Load(config, KindRoot)
	if err != nil {
		return nil, err
	}
	root := pkg.Data()
	if autoVersioned {
		root.ReplaceVersion(root.Version(), RootPackageDefaultPrettyVersion)
	}
	if config.Isset("minimum-stability") {
		stability, err := version.NormalizeStability(phpjson.ToString(config.Value("minimum-stability")))
		if err != nil {
			return nil, err
		}
		root.MinimumStability = stability
	}

	var aliases []RootAlias
	flags, references := phpjson.NewArray(), phpjson.NewArray()
	for _, kind := range LinkKinds {
		if (kind.Type != Require && kind.Type != DevRequire) || !config.Isset(kind.Section) {
			continue
		}
		links := phpjson.NewArray()
		for _, link := range root.Links(kind.Type) {
			links.SetString(link.Target, link.Constraint.PrettyString())
		}
		if aliases, err = extractAliases(links, aliases); err != nil {
			return nil, err
		}
		flags = ExtractStabilityFlags(links, root.MinimumStability, flags)
		references = ExtractReferences(links, references)
		if links.Has(name) {
			return nil, fmt.Errorf("Root package '%s' cannot require itself in its composer.json\nDid you accidentally name your root package after an external package?", name)
		}
	}
	for _, kind := range LinkKinds {
		section, ok := config.Value(kind.Section).(*phpjson.Array)
		if !ok {
			continue
		}
		for _, key := range section.Keys() {
			if err := NamingError(key.String(), true); err != "" {
				return nil, errors.New(kind.Section + "." + err)
			}
		}
	}

	root.Aliases = aliases
	root.StabilityFlags = flags
	root.References = references
	if config.Isset("prefer-stable") {
		root.PreferStable = phpjson.Truthy(config.Value("prefer-stable"))
	}
	if settings, ok := config.Value("config").(*phpjson.Array); ok {
		root.Config = settings
	}
	root.Repositories = r.Repositories
	return pkg, nil
}

// RequiredBranches is RootPackageLoader::extractRequiredBranches over the root's require and
// require-dev: the normalized dev versions each package is required at, by lowercased name. It reads the
// constraints as written, so self.version stays stable rather than becoming the root's own version.
func RequiredBranches(root Interface) map[string][]string {
	branches := map[string][]string{}
	for _, linkType := range []string{Require, DevRequire} {
		for _, link := range root.Links(linkType) {
			constraints := asClause.ReplaceAllString(link.PrettyConstraint, "")
			for _, constraint := range constraintSeparator.Split(strings.Trim(constraints, phpjson.TrimSet), -1) {
				constraint = refOrFlag.ReplaceAllString(constraint, "")
				if !startsAlnum.MatchString(constraint) || version.ParseStability(constraint) != "dev" {
					continue
				}
				if normalized, err := version.Normalize(constraint); err == nil {
					name := strings.ToLower(link.Target)
					branches[name] = append(branches[name], normalized)
				}
			}
		}
	}
	return branches
}

var (
	asClause            = lazyregexp.New(` +as +[^,\t\n\v\f\r |]+`)
	constraintSeparator = lazyregexp.New(`[\t\n\v\f\r ]*(?:\|\|?|,)[\t\n\v\f\r ]*|[\t\n\v\f\r ]+`)
	refOrFlag           = lazyregexp.New(`[#@].*$`)
	startsAlnum         = lazyregexp.New(`(?i)^[a-z0-9]`)
)

var (
	aliasPattern     = lazyregexp.New(`(?:^|\| *|, *)([^,\t\n\v\f\r #|]+)(?:#[^ ]+)? +as +([^,\t\n\v\f\r |]+)(?:\n?$| *\|| *,)`)
	aliasSource      = lazyregexp.New(`^([^,\t\n\v\f\r @]+) as .+$`)
	orSeparator      = lazyregexp.New(`[\t\n\v\f\r ]*\|\|?[\t\n\v\f\r ]*`)
	stabilityFlag    = lazyregexp.New(`(?i)^[^@]*?@(stable|RC|beta|alpha|dev)\n?$`)
	singleVersion    = lazyregexp.New(`^[^,\t\n\v\f\r @]+\n?$`)
	referenceVersion = lazyregexp.New(`^[^,\t\n\v\f\r @]+?#([a-f0-9]+)\n?$`)
)

func extractAliases(requires *phpjson.Array, aliases []RootAlias) ([]RootAlias, error) {
	for _, key := range requires.Keys() {
		name := key.String()
		value, _ := requires.Get(key)
		constraint := phpjson.ToString(value)
		m := aliasPattern.FindStringSubmatch(constraint)
		if m == nil {
			if strings.Contains(constraint, " as ") {
				return nil, errors.New(`Invalid alias definition in "` + name + `": "` + constraint + `". Aliases should be in the form "exact-version as other-exact-version".`)
			}
			continue
		}
		normalized, err := version.NormalizeFull(m[1], constraint)
		if err != nil {
			return nil, err
		}
		aliasNormalized, err := version.NormalizeFull(m[2], constraint)
		if err != nil {
			return nil, err
		}
		aliases = append(aliases, RootAlias{Package: asciiLower(name), Version: normalized, Alias: m[2], AliasNormalized: aliasNormalized})
	}
	return aliases, nil
}

// ExtractStabilityFlags is RootPackageLoader::extractStabilityFlags: the stability each requirement
// allows through an explicit @flag, or through an unstable version more unstable than the minimum.
func ExtractStabilityFlags(requires *phpjson.Array, minimumStability string, flags *phpjson.Array) *phpjson.Array {
	minimum, known := Stabilities[minimumStability]
	if !known {
		// PHP compares the missing priority as null, which no stability is below.
		minimum = -1
	}
	flags = flags.Clone()
	for _, key := range requires.Keys() {
		value, _ := requires.Get(key)
		var constraints []string
		for _, or := range orSeparator.Split(strings.Trim(phpjson.ToString(value), phpjson.TrimSet), -1) {
			constraints = append(constraints, version.SplitAnd(or)...)
		}
		name := asciiLower(key.String())

		matched := false
		for _, constraint := range constraints {
			m := stabilityFlag.FindStringSubmatch(constraint)
			if m == nil {
				continue
			}
			normalized, _ := version.NormalizeStability(m[1])
			stability := Stabilities[normalized]
			if existing, ok := flags.GetString(name); ok && phpjson.ToInt(existing) > int64(stability) {
				continue
			}
			flags.SetString(name, int64(stability))
			matched = true
		}
		if matched {
			continue
		}

		for _, constraint := range constraints {
			constraint = replaceAliasSource(constraint)
			if !singleVersion.MatchString(constraint) {
				continue
			}
			stabilityName := version.ParseStability(constraint)
			if stabilityName == "stable" {
				continue
			}
			stability := Stabilities[stabilityName]
			if existing, ok := flags.GetString(name); ok && phpjson.ToInt(existing) > int64(stability) || minimum > stability {
				continue
			}
			flags.SetString(name, int64(stability))
		}
	}
	return flags
}

// ExtractReferences is RootPackageLoader::extractReferences: the commit a dev requirement pins with #ref.
func ExtractReferences(requires *phpjson.Array, references *phpjson.Array) *phpjson.Array {
	references = references.Clone()
	for _, key := range requires.Keys() {
		value, _ := requires.Get(key)
		constraint := replaceAliasSource(phpjson.ToString(value))
		m := referenceVersion.FindStringSubmatch(constraint)
		if m != nil && version.ParseStability(constraint) == "dev" {
			references.SetString(asciiLower(key.String()), m[1])
		}
	}
	return references
}

// replaceAliasSource keeps the source of "source as alias". PCRE's "$" lets a final newline through
// without matching it, so the newline stays.
func replaceAliasSource(constraint string) string {
	body, newline := constraint, ""
	if trimmed, ok := strings.CutSuffix(constraint, "\n"); ok && !aliasSource.MatchString(constraint) {
		body, newline = trimmed, "\n"
	}
	return aliasSource.ReplaceAllString(body, "$1") + newline
}

// RootVersionFromEnv is VersionGuesser::getRootVersionFromEnv: "1.2-dev" means the 1.2.x-dev branch.
func RootVersionFromEnv(v string) string {
	if m := numericDevBranch.FindStringSubmatch(v); m != nil {
		return m[1] + ".x-dev"
	}
	return v
}

var numericDevBranch = lazyregexp.New(`(?i)^(\d+(?:\.\d+)*)-dev\n?$`)
