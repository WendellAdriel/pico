// Package configvalidator is Composer's ConfigValidator: the checks `validate` runs on a composer.json.
package configvalidator

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/jsonlint"
	"github.com/WendellAdriel/pico/internal/jsonschema"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// Result lists what Validate found, in Composer's order.
type Result struct {
	Errors, PublishErrors, Warnings []string
}

var (
	upperCase         = lazyregexp.New(`[A-Z]`)
	camelCase         = lazyregexp.New(`([a-z])([A-Z])|([A-Z])([A-Z][a-z])`)
	deprecatedGPLPlus = lazyregexp.New(`(?i)^[AL]?GPL-[123](\.[01])?\+$`)
	deprecatedGPL     = lazyregexp.New(`(?i)^[AL]?GPL-[123](\.[01])?$`)
)

// Validate is ConfigValidator::validate. loaderFlags are ValidatingArrayLoader's checks, and checkVersion
// warns about a version field. Composer stops with a TypeError on some values of the wrong type, such as
// a license that is a number; Pico skips those values instead, and the schema errors still report them.
func Validate(file string, loaderFlags packages.ValidationFlags, checkVersion bool) (Result, error) {
	var r Result
	json := jsonfile.New(file)
	decoded, err := json.Read()
	if err == nil {
		err = json.ValidateSchema(jsonschema.Lax)
		if err == nil {
			err = json.ValidateSchema(jsonschema.Strict)
			if invalid := (*jsonfile.ValidationError)(nil); errors.As(err, &invalid) {
				r.PublishErrors, err = invalid.Errors, nil
			}
		} else if invalid := (*jsonfile.ValidationError)(nil); errors.As(err, &invalid) {
			r.Errors, err = invalid.Errors, nil
		}
	}
	if err != nil {
		r.Errors = append(r.Errors, err.Error())
		return r, nil
	}

	manifest, isArray := decoded.(*phpjson.Array)
	if isArray {
		content, err := os.ReadFile(file) // #nosec G304 -- the file the user asked to validate.
		if err != nil {
			return r, err
		}
		if lint := jsonlint.Lint(string(content), jsonlint.DetectKeyConflicts); lint != nil && lint.DuplicateKey != "" {
			r.warn(fmt.Sprintf("Key %s is a duplicate in %s at line %d", lint.DuplicateKey, file, lint.Line))
		}
	} else {
		manifest = phpjson.NewArray()
	}

	r.checkLicense(manifest)
	if checkVersion && manifest.Isset("version") {
		r.warn("The version field is present, it is recommended to leave it out if the package is published on Packagist.")
	}
	if name, ok := get(manifest, "name").(string); ok && phpjson.Truthy(name) && upperCase.MatchString(name) {
		suggest := strings.ToLower(camelCase.ReplaceAllString(name, "${1}${3}-${2}${4}"))
		r.PublishErrors = append(r.PublishErrors, fmt.Sprintf(
			`Name "%s" does not match the best practice (e.g. lower-cased/with-dashes). We suggest using "%s" instead. As such you will not be able to submit it to Packagist.`,
			name, suggest))
	}
	if get(manifest, "type") == "composer-installer" {
		r.warn("The package type 'composer-installer' is deprecated. Please distribute your custom installers as plugins from now on. See https://getcomposer.org/doc/articles/plugins.md for plugin documentation.")
	}
	r.checkLinks(manifest)
	r.checkScripts(manifest)
	autoload := array(manifest, "autoload")
	for _, kind := range []string{"psr-0", "psr-4"} {
		if prefixes := array(autoload, kind); prefixes.Isset("") {
			r.warn("Defining autoload." + kind + " with an empty namespace prefix is a bad idea for performance")
		}
	}

	if !isArray {
		return r, nil
	}
	data := manifest.DeepClone()
	if !data.Isset("version") {
		data.SetString("version", "1.0.0")
	}
	if !data.Isset("name") {
		data.SetString("name", "dummy/dummy")
	}
	loader := packages.ValidatingLoader{Loader: packages.Loader{}, Flags: loaderFlags}
	_, warnings, err := loader.Load(data, packages.KindComplete)
	if invalid := (*packages.InvalidPackageError)(nil); errors.As(err, &invalid) {
		r.Errors = append(r.Errors, invalid.Errors...)
	} else if err != nil {
		return r, err
	}
	r.Warnings = append(r.Warnings, warnings...)
	return r, nil
}

func (r *Result) warn(message string) { r.Warnings = append(r.Warnings, message) }

// checkLicense asks for a license and points deprecated SPDX identifiers to their replacements.
func (r *Result) checkLicense(manifest *phpjson.Array) {
	license := get(manifest, "license")
	if !phpjson.Truthy(license) {
		r.warn(`No license specified, it is recommended to do so. For closed-source software you may use "proprietary" as license.`)
		return
	}
	var licenses []any
	if list, ok := license.(*phpjson.Array); ok {
		licenses = values(list)
	} else {
		licenses = []any{license}
	}
	for _, value := range licenses {
		id, ok := value.(string)
		if !ok || id == "proprietary" {
			continue
		}
		spdx, found := packages.SPDXLicenseByIdentifier(id)
		if !found || !spdx.Deprecated {
			continue
		}
		switch {
		case deprecatedGPLPlus.MatchString(id):
			r.warn(fmt.Sprintf(`License "%s" is a deprecated SPDX license identifier, use "%s-or-later" instead`, id, strings.ReplaceAll(id, "+", "")))
		case deprecatedGPL.MatchString(id):
			r.warn(fmt.Sprintf(`License "%s" is a deprecated SPDX license identifier, use "%s-only" or "%s-or-later" instead`, id, id, id))
		default:
			r.warn(fmt.Sprintf(`License "%s" is a deprecated SPDX license identifier, see https://spdx.org/licenses/`, id))
		}
	}
}

// checkLinks warns about packages in both require sections, requirements that provide or replace
// satisfies, and requirements pointing at a commit.
func (r *Result) checkLinks(manifest *phpjson.Array) {
	require, requireDev := array(manifest, "require"), array(manifest, "require-dev")
	if manifest.Isset("require") && manifest.Isset("require-dev") {
		var both []string
		for _, key := range require.Keys() {
			if _, ok := requireDev.Get(key); ok {
				both = append(both, key.String())
			}
		}
		if len(both) > 0 {
			verb := "is"
			if len(both) > 1 {
				verb = "are"
			}
			r.warn(strings.Join(both, ", ") + " " + verb + " required both in require and require-dev, this can lead to unexpected behavior")
		}
	}
	for _, linkType := range []string{"provide", "replace"} {
		if !manifest.Isset(linkType) {
			continue
		}
		for _, requireType := range []string{"require", "require-dev"} {
			if !manifest.Isset(requireType) {
				continue
			}
			for _, name := range array(manifest, linkType).Keys() {
				if array(manifest, requireType).Isset(name.String()) {
					r.warn("The package " + name.String() + " in " + requireType + " is also listed in " + linkType + " which satisfies the requirement. Remove it from " + linkType + " if you wish to install it.")
				}
			}
		}
	}
	// array_merge: a require-dev constraint replaces the require one but keeps its position.
	merged := phpjson.NewArray()
	for _, links := range []*phpjson.Array{require, requireDev} {
		for _, key := range links.Keys() {
			value, _ := links.Get(key)
			merged.SetString(key.String(), value)
		}
	}
	for _, key := range merged.Keys() {
		value, _ := merged.Get(key)
		if constraint, ok := value.(string); ok && strings.Contains(constraint, "#") {
			r.warn(fmt.Sprintf(`The package "%s" is pointing to a commit-ref, this is bad practice and can cause unforeseen issues.`, key.String()))
		}
	}
}

// checkScripts warns about descriptions and aliases of scripts that do not exist.
func (r *Result) checkScripts(manifest *phpjson.Array) {
	scripts := array(manifest, "scripts")
	for _, check := range []struct{ key, what string }{{"scripts-descriptions", "Description"}, {"scripts-aliases", "Aliases"}} {
		for _, name := range array(manifest, check.key).Keys() {
			if _, ok := scripts.Get(name); !ok {
				r.warn(fmt.Sprintf(`%s for non-existent script "%s" found in "%s"`, check.what, name.String(), check.key))
			}
		}
	}
}

func get(manifest *phpjson.Array, key string) any {
	value, _ := manifest.GetString(key)
	return value
}

// array is the array at key, or an empty one when the value is missing or not an array.
func array(manifest *phpjson.Array, key string) *phpjson.Array {
	if list, ok := get(manifest, key).(*phpjson.Array); ok {
		return list
	}
	return phpjson.NewArray()
}

func values(list *phpjson.Array) []any {
	var out []any
	for _, key := range list.Keys() {
		value, _ := list.Get(key)
		out = append(out, value)
	}
	return out
}
