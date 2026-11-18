package packages

import (
	"slices"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpfilter"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpurl"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// ValidationFlags are ValidatingArrayLoader's CHECK_* flags.
type ValidationFlags int

const (
	// CheckUnboundConstraints warns about requirements without an upper bound.
	CheckUnboundConstraints ValidationFlags = 1
	// CheckStrictConstraints warns about exact version requirements.
	CheckStrictConstraints ValidationFlags = 2
	// CheckAll turns on every check.
	CheckAll = CheckUnboundConstraints | CheckStrictConstraints
)

// InvalidPackageError is InvalidPackageException: the errors that stopped a package from loading, and
// the warnings found along the way.
type InvalidPackageError struct {
	Errors, Warnings []string
	Data             *phpjson.Array
}

func (e *InvalidPackageError) Card() ui.Card {
	card := ui.Card{Tone: ui.ToneError, Title: "Invalid package data"}
	for _, problem := range append(slices.Clone(e.Errors), e.Warnings...) {
		card.Body = append(card.Body, ui.Escape("• "+problem))
	}
	return card
}

func (e *InvalidPackageError) Error() string {
	return "Invalid package information: \n" + strings.Join(append(slices.Clone(e.Errors), e.Warnings...), "\n")
}

// ValidatingLoader is Composer's ValidatingArrayLoader: it checks package data, drops invalid optional
// values with a warning, and refuses data with errors before loading it.
//
// It reads "time" in the formats ParseDate knows rather than all of PHP's DateTime, so a date it cannot read
// gets no error and counts as unknown for the license check.
type ValidatingLoader struct {
	Loader Loader
	Flags  ValidationFlags
}

var (
	typePattern      = lazyregexp.New(`^[A-Za-z0-9-]+\n?$`)
	keywordPattern   = lazyregexp.New(`^[\p{N}\p{L} ._-]+\n?$`)
	linkKeyPattern   = lazyregexp.New(`^[A-Za-z0-9_./-]+\n?$`)
	leadingDash      = lazyregexp.New(`^[ \t\n\v\f\r]*-`)
	parentDirSegment = lazyregexp.New(`(?:^|[\\/])\.\.(?:[\\/]|\n?$)`)
	unsafeBinChars   = lazyregexp.New("[*$`\"&^|<>()%!;\x00-\x1f\x7f]")
	perforceShell    = lazyregexp.New(`^[ \t\n\v\f\r]*(?:[rR][sS][hH]|[jJ][sS][hH])[ \t\n\v\f\r]*:`)
	perforcePort     = lazyregexp.New(`^(?:(?:[tT][cC][pP]|[sS][sS][lL])(?:4|6|46|64)?:)?(?:\[[0-9a-fA-F:.]+\]|[a-zA-Z0-9._][a-zA-Z0-9._-]*)(?::[a-zA-Z0-9._][a-zA-Z0-9._-]*)?$`)
)

// IsValidPerforcePort is Perforce::isValidPort: [tcp|ssl:][host:]port, never an rsh: or jsh: command.
func IsValidPerforcePort(url string) bool {
	return !perforceShell.MatchString(url) && perforcePort.MatchString(url)
}

// IsSafeBinPath is BinaryInstaller::isSafeBinPath: no shell metacharacters or control characters.
func IsSafeBinPath(bin string) bool { return !unsafeBinChars.MatchString(bin) }

type validation struct {
	config           *phpjson.Array
	errors, warnings []string
	flags            ValidationFlags
}

func (v *validation) errorf(parts ...string) { v.errors = append(v.errors, strings.Join(parts, "")) }
func (v *validation) warningf(parts ...string) {
	v.warnings = append(v.warnings, strings.Join(parts, ""))
}

func (v *validation) get(key string) any {
	value, _ := v.config.GetString(key)
	return value
}

func (v *validation) isset(key string) bool { return v.config.Isset(key) }

// Load validates the data and loads it with the wrapped loader. Warnings are returned alongside the
// package; errors come back as an *InvalidPackageError that also lists the warnings.
func (l ValidatingLoader) Load(config *phpjson.Array, kind Kind) (Interface, []string, error) {
	v := &validation{config: config.DeepClone(), flags: l.Flags}
	v.validate(config)
	if len(v.errors) > 0 {
		return nil, v.warnings, &InvalidPackageError{Errors: v.errors, Warnings: v.warnings, Data: config}
	}
	pkg, err := l.Loader.Load(v.config, kind)
	return pkg, v.warnings, err
}

func (v *validation) validate(original *phpjson.Array) {
	v.validateString("name", true)
	if name, ok := original.GetString("name"); ok && name != nil {
		if s, isString := name.(string); isString {
			if err := NamingError(s, false); err != "" {
				v.errorf("name : ", err)
			}
		}
	}
	v.validateVersion()
	v.validatePlatform()
	v.validateRegex("type", typePattern, "[A-Za-z0-9-]+")
	v.validateString("target-dir")
	v.validateArray("extra")
	v.validateBin()
	v.validateArray("scripts")
	v.validateString("description")
	v.validateURL("homepage")
	v.validateFlatArray("keywords", keywordPattern, `[\p{N}\p{L} ._-]+`)
	v.validateString("time")
	v.validateLicense(v.releaseDate())
	v.validateAuthors()
	v.validateSupport()
	v.validateFunding()
	v.validatePhpExt()
	v.validateLinks()
	v.validateSuggest()
	v.validateMinimumStability()
	v.validateAutoload()
	v.validateSourceDist()
	v.validateFlatArray("include-path", nil, "")
	v.validateArray("transport-options")
	v.validateBranchAlias()
}

func (v *validation) validateVersion() {
	if !v.isset("version") {
		return
	}
	raw := v.get("version")
	if _, isArray := raw.(*phpjson.Array); isArray {
		v.validateString("version")
		return
	}
	s := phpjson.ToString(raw)
	v.config.SetString("version", s)
	if _, err := version.Normalize(s); err != nil {
		v.errorf("version : invalid value (", s, "): ", err.Error())
		v.config.DeleteString("version")
	}
}

func (v *validation) validatePlatform() {
	platform := phpjson.Path(v.config, "config", "platform")
	if platform == nil {
		return
	}
	entries, ok := platform.(*phpjson.Array)
	if !ok {
		entries = phpjson.List(platform)
	}
	for _, key := range entries.Keys() {
		value, _ := entries.Get(key)
		if value == false {
			continue
		}
		s, isString := value.(string)
		if !isString {
			v.errorf("config.platform.", key.String(), " : invalid value (", phpjson.DebugType(value), " ", phpjson.VarExport(value, ""), "): expected string or false")
			continue
		}
		if _, err := version.Normalize(s); err != nil {
			v.errorf("config.platform.", key.String(), " : invalid value (", s, "): ", err.Error())
		}
	}
}

func (v *validation) validateBin() {
	if !v.isset("bin") {
		return
	}
	if _, isString := v.get("bin").(string); isString {
		v.validateString("bin")
	} else {
		v.validateFlatArray("bin", nil, "")
	}
	switch bin := v.get("bin").(type) {
	case string:
		if err := binError(bin); err != "" {
			v.errorf("bin : invalid value (", bin, "), ", err)
			v.config.DeleteString("bin")
		}
	case *phpjson.Array:
		for _, key := range bin.Keys() {
			value, _ := bin.Get(key)
			if s, ok := value.(string); ok {
				if err := binError(s); err != "" {
					v.errorf("bin.", key.String(), " : invalid value (", s, "), ", err)
					bin.Delete(key)
				}
			}
		}
	}
}

func binError(bin string) string {
	if parentDirSegment.MatchString(bin) {
		return `must not contain a ".." path component`
	}
	if !IsSafeBinPath(bin) {
		return "must not contain any of the characters *$`\"&^|<>()%!; nor control characters"
	}
	return ""
}

// releaseDate is the parsed "time", or nil without one or when Pico cannot read it.
func (v *validation) releaseDate() *time.Time {
	raw, ok := v.get("time").(string)
	if !ok || isDigits(raw) {
		return nil
	}
	return ParseDate(raw)
}

// validateLicense drops licenses that are not strings and, for releases from the last 8 days or without
// a date, warns about identifiers that are not SPDX expressions.
func (v *validation) validateLicense(releaseDate *time.Time) {
	if !v.isset("license") {
		return
	}
	var licenses *phpjson.Array
	switch license := v.get("license").(type) {
	case string:
		licenses = phpjson.List(license)
	case *phpjson.Array:
		licenses = license.Clone()
	default:
		v.warningf("License must be a string or array of strings, got ", phpjson.MustEncode(license, 0), ".")
		v.config.DeleteString("license")
		return
	}
	for _, key := range licenses.Keys() {
		value, _ := licenses.Get(key)
		if _, ok := value.(string); !ok {
			v.warningf("License ", phpjson.MustEncode(value, 0), " should be a string.")
			licenses.Delete(key)
		}
	}
	if releaseDate == nil || !releaseDate.Before(time.Now().AddDate(0, 0, -8)) {
		for _, key := range licenses.Keys() {
			value, _ := licenses.Get(key)
			v.checkSPDX(value.(string))
		}
	}
	v.config.SetString("license", licenses.ArrayValues())
}

// checkSPDX accepts "proprietary" alone or in place of an identifier, as Composer does.
func (v *validation) checkSPDX(license string) {
	if license == "proprietary" {
		return
	}
	candidate := strings.ReplaceAll(license, "proprietary", "MIT")
	switch {
	case ValidSPDXLicense(candidate):
	case ValidSPDXLicense(strings.Trim(candidate, " \t\n\r\x00\v")):
		v.warningf("License ", phpjson.MustEncode(license, 0), " must not contain extra spaces, make sure to trim it.")
	default:
		v.warningf("License ", phpjson.MustEncode(license, 0), " is not a valid SPDX license identifier, see https://spdx.org/licenses/ if you use an open license.\n",
			`If the software is closed-source, you may use "proprietary" as license.`)
	}
}

func (v *validation) validateAuthors() {
	if !v.validateArray("authors") {
		return
	}
	authors := v.get("authors").(*phpjson.Array)
	for _, key := range authors.Keys() {
		value, _ := authors.Get(key)
		author, ok := value.(*phpjson.Array)
		if !ok {
			v.errorf("authors.", key.String(), " : should be an array, ", phpjson.DebugType(value), " given")
			authors.Delete(key)
			continue
		}
		original := author.Clone()
		for _, field := range []string{"homepage", "email", "name", "role"} {
			if fieldValue, set := author.GetString(field); set && fieldValue != nil {
				if _, isString := fieldValue.(string); !isString {
					v.errorf("authors.", key.String(), ".", field, " : invalid value, must be a string")
					author.DeleteString(field)
				}
			}
		}
		if homepage, set := original.GetString("homepage"); set && homepage != nil && !filterURL(homepage, "http", "https") {
			v.warningf("authors.", key.String(), ".homepage : invalid value (", phpjson.ToString(homepage), "), must be an http/https URL")
			author.DeleteString("homepage")
		}
		if email, set := original.GetString("email"); set && email != nil && !validEmail(email) {
			v.warningf("authors.", key.String(), ".email : invalid value (", phpjson.ToString(email), "), must be a valid email address")
			author.DeleteString("email")
		}
		if author.Len() == 0 {
			authors.Delete(key)
		}
	}
	if authors.Len() == 0 {
		v.config.DeleteString("authors")
	}
}

func validEmail(value any) bool {
	if _, isArray := value.(*phpjson.Array); isArray {
		return false
	}
	return phpfilter.ValidEmail(phpjson.ToString(value), false)
}

func (v *validation) validateSupport() {
	if !v.validateArray("support") {
		return
	}
	support := v.get("support").(*phpjson.Array)
	for _, key := range []string{"issues", "forum", "wiki", "source", "email", "irc", "docs", "rss", "chat", "security"} {
		if value, set := support.GetString(key); set && value != nil {
			if _, isString := value.(string); !isString {
				v.errorf("support.", key, " : invalid value, must be a string")
				support.DeleteString(key)
			}
		}
	}
	if email, set := support.GetString("email"); set && email != nil && !validEmail(email) {
		v.warningf("support.email : invalid value (", phpjson.ToString(email), "), must be a valid email address")
		support.DeleteString("email")
	}
	if irc, set := support.GetString("irc"); set && irc != nil && !filterURL(irc, "irc", "ircs") {
		v.warningf("support.irc : invalid value (", phpjson.ToString(irc), "), must be a irc://<server>/<channel> or ircs:// URL")
		support.DeleteString("irc")
	}
	for _, key := range []string{"issues", "forum", "wiki", "source", "docs", "chat", "security"} {
		if value, set := support.GetString(key); set && value != nil && !filterURL(value, "http", "https") {
			v.warningf("support.", key, " : invalid value (", phpjson.ToString(value), "), must be an http/https URL")
			support.DeleteString(key)
		}
	}
	if support.Len() == 0 {
		v.config.DeleteString("support")
	}
}

func (v *validation) validateFunding() {
	if !v.validateArray("funding") {
		return
	}
	funding := v.get("funding").(*phpjson.Array)
	for _, key := range funding.Keys() {
		value, _ := funding.Get(key)
		option, ok := value.(*phpjson.Array)
		if !ok {
			v.errorf("funding.", key.String(), " : should be an array, ", phpjson.DebugType(value), " given")
			funding.Delete(key)
			continue
		}
		original := option.Clone()
		for _, field := range []string{"type", "url"} {
			if fieldValue, set := option.GetString(field); set && fieldValue != nil {
				if _, isString := fieldValue.(string); !isString {
					v.errorf("funding.", key.String(), ".", field, " : invalid value, must be a string")
					option.DeleteString(field)
				}
			}
		}
		if url, set := original.GetString("url"); set && url != nil && !filterURL(url, "http", "https") {
			v.warningf("funding.", key.String(), ".url : invalid value (", phpjson.ToString(url), "), must be an http/https URL")
			option.DeleteString("url")
		}
		if option.Len() == 0 {
			funding.Delete(key)
		}
	}
	if funding.Len() == 0 {
		v.config.DeleteString("funding")
	}
}

var (
	downloadURLMethods = []string{"composer-default", "pre-packaged-source", "pre-packaged-binary"}
	osFamilies         = []string{"windows", "bsd", "darwin", "solaris", "linux", "unknown"}
)

func (v *validation) validatePhpExt() {
	if !v.isset("php-ext") || !v.validateArray("php-ext") {
		return
	}
	if typ, _ := v.get("type").(string); typ != "php-ext" && typ != "php-ext-zend" {
		v.errorf(`php-ext can only be set by packages of type "php-ext" or "php-ext-zend" which must be C extensions`)
		v.config.DeleteString("php-ext")
		return
	}
	ext := v.get("php-ext").(*phpjson.Array)
	typed := func(key, want string, ok func(any) bool) {
		if value, set := ext.GetString(key); set && value != nil && !ok(value) {
			v.errorf("php-ext.", key, " : should be ", want, ", ", phpjson.DebugType(value), " given")
			ext.DeleteString(key)
		}
	}
	isString := func(x any) bool { _, ok := x.(string); return ok }
	isBool := func(x any) bool { _, ok := x.(bool); return ok }
	typed("extension-name", "a string", isString)
	typed("priority", "an integer", func(x any) bool { _, ok := x.(int64); return ok })
	typed("support-zts", "a boolean", isBool)
	typed("support-nts", "a boolean", isBool)
	typed("build-path", "a string or null", isString)
	v.validateDownloadURLMethod(ext)
	v.validateOSFamilies(ext)
	v.validateConfigureOptions(ext)
	if ext.Len() == 0 {
		v.config.DeleteString("php-ext")
	}
}

func (v *validation) validateDownloadURLMethod(ext *phpjson.Array) {
	value, set := ext.GetString("download-url-method")
	if !set || value == nil {
		return
	}
	var methods *phpjson.Array
	switch m := value.(type) {
	case *phpjson.Array:
		methods = m
	case string:
		methods = phpjson.List(m)
	default:
		v.errorf("php-ext.download-url-method : should be an array or a string, ", phpjson.DebugType(value), " given")
		ext.DeleteString("download-url-method")
		return
	}
	if methods.Len() == 0 {
		v.errorf("php-ext.download-url-method : must contain at least one element")
		ext.DeleteString("download-url-method")
		return
	}
	for _, key := range methods.Keys() {
		method, _ := methods.Get(key)
		s, ok := method.(string)
		switch {
		case !ok:
			v.errorf("php-ext.download-url-method.", key.String(), " : should be a string, ", phpjson.DebugType(method), " given")
			ext.DeleteString("download-url-method")
		case !slices.Contains(downloadURLMethods, s):
			v.errorf("php-ext.download-url-method.", key.String(), " : invalid value (", s, "), must be one of ", strings.Join(downloadURLMethods, ", "))
			ext.DeleteString("download-url-method")
		}
	}
}

func (v *validation) validateOSFamilies(ext *phpjson.Array) {
	if ext.Isset("os-families") && ext.Isset("os-families-exclude") {
		v.errorf("php-ext : os-families and os-families-exclude cannot both be specified")
		ext.DeleteString("os-families")
		ext.DeleteString("os-families-exclude")
		return
	}
	for _, field := range []string{"os-families", "os-families-exclude"} {
		value, set := ext.GetString(field)
		if !set || value == nil {
			continue
		}
		families, ok := value.(*phpjson.Array)
		switch {
		case !ok:
			v.errorf("php-ext.", field, " : should be an array, ", phpjson.DebugType(value), " given")
			ext.DeleteString(field)
			continue
		case families.Len() == 0:
			v.errorf("php-ext.", field, " : must contain at least one element")
			ext.DeleteString(field)
			continue
		}
		for _, key := range families.Keys() {
			family, _ := families.Get(key)
			s, isString := family.(string)
			switch {
			case !isString:
				v.errorf("php-ext.", field, ".", key.String(), " : should be a string, ", phpjson.DebugType(family), " given")
				families.Delete(key)
			case !slices.Contains(osFamilies, s):
				v.errorf("php-ext.", field, ".", key.String(), " : invalid value (", s, "), must be one of ", strings.Join(osFamilies, ", "))
				families.Delete(key)
			}
		}
		if families.Len() == 0 {
			ext.DeleteString(field)
		}
	}
}

func (v *validation) validateConfigureOptions(ext *phpjson.Array) {
	value, set := ext.GetString("configure-options")
	if !set || value == nil {
		return
	}
	options, ok := value.(*phpjson.Array)
	if !ok {
		v.errorf("php-ext.configure-options : should be an array, ", phpjson.DebugType(value), " given")
		ext.DeleteString("configure-options")
		return
	}
	for _, key := range options.Keys() {
		raw, _ := options.Get(key)
		option, isArray := raw.(*phpjson.Array)
		prefix := "php-ext.configure-options." + key.String()
		switch {
		case !isArray:
			v.errorf(prefix, " : should be an array, ", phpjson.DebugType(raw), " given")
			options.Delete(key)
			continue
		case !option.Isset("name"):
			v.errorf(prefix, ".name : must be present")
			options.Delete(key)
			continue
		}
		if name, _ := option.GetString("name"); !isStringValue(name) {
			v.errorf(prefix, ".name : should be a string, ", phpjson.DebugType(name), " given")
			options.Delete(key)
			continue
		}
		if needs, set := option.GetString("needs-value"); set && needs != nil {
			if _, isBool := needs.(bool); !isBool {
				v.errorf(prefix, ".needs-value : should be a boolean, ", phpjson.DebugType(needs), " given")
				option.DeleteString("needs-value")
			}
		}
		if description, set := option.GetString("description"); set && description != nil && !isStringValue(description) {
			v.errorf(prefix, ".description : should be a string, ", phpjson.DebugType(description), " given")
			option.DeleteString("description")
		}
	}
	if options.Len() == 0 {
		ext.DeleteString("configure-options")
	}
}

func isStringValue(v any) bool {
	_, ok := v.(string)
	return ok
}

var (
	unboundConstraint = version.NewSingle(version.OpEQ, "10000000-dev")
	devLowerBound     = version.NewSingle(version.OpGE, "1.0.0.0-dev")
)

func (v *validation) validateLinks() {
	for _, kind := range LinkKinds {
		linkType := kind.Section
		if !v.validateArray(linkType) {
			continue
		}
		links := v.get(linkType).(*phpjson.Array)
		for _, key := range links.Clone().Keys() {
			pkg := key.String()
			constraint, _ := links.Get(key)
			if name, ok := v.get("name").(string); ok && asciiLower(pkg) == asciiLower(name) {
				v.errorf(linkType, ".", pkg, " : a package cannot set a ", linkType, " on itself")
				links.Delete(key)
				continue
			}
			if err := NamingError(pkg, true); err != "" {
				v.warningf(linkType, ".", err)
			} else if !linkKeyPattern.MatchString(pkg) {
				v.errorf(linkType, ".", pkg, " : invalid key, package names must be strings containing only [A-Za-z0-9_./-]")
			}
			s, isString := constraint.(string)
			switch {
			case !isString:
				v.errorf(linkType, ".", pkg, " : invalid value, must be a string containing a version constraint")
				links.Delete(key)
			case s != "self.version":
				parsed, err := version.ParseConstraints(s)
				if err != nil {
					v.errorf(linkType, ".", pkg, " : invalid version constraint (", err.Error(), ")")
					links.Delete(key)
					continue
				}
				single, isSingle := parsed.(*version.Single)
				switch {
				case v.flags&CheckUnboundConstraints != 0 && linkType == "require" && parsed.Matches(unboundConstraint) && !IsPlatformPackage(pkg):
					v.warningf(linkType, ".", pkg, " : unbound version constraints (", s, ") should be avoided")
				case v.flags&CheckStrictConstraints != 0 && linkType == "require" && isSingle && single.Op() == version.OpEQ && devLowerBound.Matches(parsed):
					v.warningf(linkType, ".", pkg, " : exact version constraints (", s, ") should be avoided if the package follows semantic versioning")
				}
				if _, none := version.CompactConstraint(parsed).(*version.MatchNone); none {
					v.warningf(linkType, ".", pkg, " : this version constraint cannot possibly match anything (", s, ")")
				}
			}
			if linkType == "conflict" && conflictsWithReplace(v.get("replace"), links) {
				v.errorf(linkType, ".", pkg, " : you cannot conflict with a package that is also replaced, as replace already creates an implicit conflict rule")
				links.Delete(key)
			}
		}
	}
}

func conflictsWithReplace(replace any, conflicts *phpjson.Array) bool {
	replaced, ok := replace.(*phpjson.Array)
	if !ok {
		return false
	}
	for _, key := range replaced.Keys() {
		if _, found := conflicts.Get(key); found {
			return true
		}
	}
	return false
}

func (v *validation) validateSuggest() {
	if !v.validateArray("suggest") {
		return
	}
	suggest := v.get("suggest").(*phpjson.Array)
	for _, key := range suggest.Keys() {
		value, _ := suggest.Get(key)
		if !isStringValue(value) {
			v.errorf("suggest.", key.String(), " : invalid value, must be a string describing why the package is suggested")
			suggest.Delete(key)
		}
	}
}

func (v *validation) validateMinimumStability() {
	if !v.validateString("minimum-stability") {
		return
	}
	s := v.get("minimum-stability").(string)
	if _, ok := Stabilities[asciiLower(s)]; !ok && s != "RC" {
		v.errorf("minimum-stability : invalid value (", s, "), must be one of ", strings.Join(StabilityNames, ", "))
		v.config.DeleteString("minimum-stability")
	}
}

var autoloadTypes = []string{"psr-0", "psr-4", "classmap", "files", "exclude-from-classmap"}

func (v *validation) validateAutoload() {
	if v.validateArray("autoload") {
		autoload := v.get("autoload").(*phpjson.Array)
		for _, key := range autoload.Keys() {
			typ := key.String()
			typeConfig, _ := autoload.Get(key)
			if !slices.Contains(autoloadTypes, typ) {
				v.errorf("autoload : invalid value (", typ, "), must be one of ", strings.Join(autoloadTypes, ", "))
				autoload.Delete(key)
			}
			if namespaces, ok := typeConfig.(*phpjson.Array); ok && typ == "psr-4" {
				for _, ns := range namespaces.Keys() {
					name := ns.String()
					if name != "" && !strings.HasSuffix(name, `\`) {
						v.errorf("autoload.psr-4 : invalid value (", name, "), namespaces must end with a namespace separator, should be ", name, `\\`)
					}
				}
			}
		}
	}
	if phpjson.Path(v.config, "autoload", "psr-4") != nil && v.isset("target-dir") {
		v.errorf("target-dir : this can not be used together with the autoload.psr-4 setting, remove target-dir to upgrade to psr-4")
		v.get("autoload").(*phpjson.Array).DeleteString("psr-4")
	}
}

func (v *validation) validateSourceDist() {
	for _, srcType := range []string{"source", "dist"} {
		if !v.validateArray(srcType) {
			continue
		}
		data := v.get(srcType).(*phpjson.Array)
		typ, hasType := data.GetString("type")
		url, hasURL := data.GetString("url")
		ref, hasRef := data.GetString("reference")
		hasType, hasURL, hasRef = hasType && typ != nil, hasURL && url != nil, hasRef && ref != nil
		if !hasType {
			v.errorf(srcType, ".type : must be present")
		}
		if !hasURL {
			v.errorf(srcType, ".url : must be present")
		}
		if srcType == "source" && !hasRef {
			v.errorf(srcType, ".reference : must be present")
		}
		if hasType && !isStringValue(typ) {
			v.errorf(srcType, ".type : should be a string, ", phpjson.DebugType(typ), " given")
		}
		if hasURL && !isStringValue(url) {
			v.errorf(srcType, ".url : should be a string, ", phpjson.DebugType(url), " given")
		}
		if _, isInt := ref.(int64); hasRef && !isStringValue(ref) && !isInt {
			v.errorf(srcType, ".reference : should be a string or int, ", phpjson.DebugType(ref), " given")
		}
		if hasRef && leadingDash.MatchString(phpjson.ToString(ref)) {
			v.errorf(srcType, `.reference : must not start with a "-", "`, phpjson.ToString(ref), `" given`)
		}
		if hasURL && leadingDash.MatchString(phpjson.ToString(url)) {
			v.errorf(srcType, `.url : must not start with a "-", "`, phpjson.ToString(url), `" given`)
		}
		if s, ok := url.(string); srcType == "source" && typ == "perforce" && ok && !IsValidPerforcePort(s) {
			v.errorf(srcType, `.url : invalid Perforce port ("`, s, `"), it must be of the form [tcp|ssl:][host:]port`)
		}
	}
}

func (v *validation) validateBranchAlias() {
	raw := phpjson.Path(v.config, "extra", "branch-alias")
	if raw == nil {
		return
	}
	aliases, ok := raw.(*phpjson.Array)
	if !ok {
		v.errorf("extra.branch-alias : must be an array of versions => aliases")
		return
	}
	for _, key := range aliases.Keys() {
		source := key.String()
		value, _ := aliases.Get(key)
		target, isString := value.(string)
		if !isString {
			v.warningf("extra.branch-alias.", source, " : the target branch (", phpjson.MustEncode(value, 0), `) must be a string, "`, phpjson.DebugType(value), `" received.`)
			aliases.Delete(key)
			continue
		}
		if !strings.HasSuffix(target, "-dev") {
			v.warningf("extra.branch-alias.", source, " : the target branch (", target, ") must end in -dev")
			aliases.Delete(key)
			continue
		}
		if !strings.HasSuffix(version.NormalizeBranch(target[:len(target)-4]), "-dev") {
			v.warningf("extra.branch-alias.", source, " : the target branch (", target, ") must be a parseable number like 2.0-dev")
			aliases.Delete(key)
			continue
		}
		sourcePrefix, sourceOK := version.ParseNumericAliasPrefix(source)
		targetPrefix, targetOK := version.ParseNumericAliasPrefix(target)
		if sourceOK && targetOK && !hasPrefixFold(targetPrefix, sourcePrefix) {
			v.warningf("extra.branch-alias.", source, " : the target branch (", target, ") is not a valid numeric alias for this version")
			aliases.Delete(key)
		}
	}
}

func (v *validation) validateRegex(property string, pattern *lazyregexp.Regexp, source string) bool {
	if !v.validateString(property) {
		return false
	}
	value := v.get(property).(string)
	if !pattern.MatchString(value) {
		v.warningf(property, " : invalid value (", value, "), must match ", source)
		v.config.DeleteString(property)
		return false
	}
	return true
}

func (v *validation) validateString(property string, mandatory ...bool) bool {
	value := v.get(property)
	if value != nil && !isStringValue(value) {
		v.errorf(property, " : should be a string, ", phpjson.DebugType(value), " given")
		v.config.DeleteString(property)
		return false
	}
	if value == nil || strings.Trim(value.(string), " \t\n\r\x00\x0B") == "" {
		if len(mandatory) > 0 && mandatory[0] {
			v.errorf(property, " : must be present")
		}
		v.config.DeleteString(property)
		return false
	}
	return true
}

func (v *validation) validateArray(property string) bool {
	value := v.get(property)
	array, isArray := value.(*phpjson.Array)
	if value != nil && !isArray {
		v.errorf(property, " : should be an array, ", phpjson.DebugType(value), " given")
		v.config.DeleteString(property)
		return false
	}
	if value == nil || array.Len() == 0 {
		v.config.DeleteString(property)
		return false
	}
	return true
}

func (v *validation) validateFlatArray(property string, pattern *lazyregexp.Regexp, source string) bool {
	if !v.validateArray(property) {
		return false
	}
	values := v.get(property).(*phpjson.Array)
	pass := true
	for _, key := range values.Keys() {
		value, _ := values.Get(key)
		switch value.(type) {
		case string, int64, float64:
		default:
			v.errorf(property, ".", key.String(), " : must be a string or int, ", phpjson.DebugType(value), " given")
			values.Delete(key)
			pass = false
			continue
		}
		if pattern != nil && !pattern.MatchString(phpjson.ToString(value)) {
			v.warningf(property, ".", key.String(), " : invalid value (", phpjson.ToString(value), "), must match ", source)
			values.Delete(key)
			pass = false
		}
	}
	return pass
}

func (v *validation) validateURL(property string) bool {
	if !v.validateString(property) {
		return false
	}
	value := v.get(property).(string)
	if !filterURL(value, "http", "https") {
		v.warningf(property, " : invalid value (", value, "), must be an http/https URL")
		v.config.DeleteString(property)
		return false
	}
	return true
}

// filterURL accepts an empty string or a URL with a host and one of the schemes.
func filterURL(value any, schemes ...string) bool {
	if _, isArray := value.(*phpjson.Array); isArray {
		return false
	}
	s := phpjson.ToString(value)
	if s == "" {
		return value == ""
	}
	bits := phpurl.Parse(s)
	if bits == nil || bits.Scheme == nil || bits.Host == nil || *bits.Scheme == "" || *bits.Scheme == "0" || *bits.Host == "" || *bits.Host == "0" {
		return false
	}
	return slices.Contains(schemes, *bits.Scheme)
}
