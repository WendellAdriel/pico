package platform

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/version"
)

// The versions Pico reports for Composer's own platform packages: those of the pinned Composer.
const (
	ComposerVersion   = "2.11.2"
	PluginAPIVersion  = "2.11.0"
	RuntimeAPIVersion = "2.2.2"
)

// Repository is Composer's PlatformRepository: the platform packages, after config.platform overrides.
// Without overrides it is the real platform that installs and runtime checks compare against.
type Repository struct {
	Packages []*packages.Package
	// Disabled are the packages config.platform sets to false, with their actual versions.
	Disabled []*packages.Package
	// PHPVersion is the overridden php version as major.minor.patch, or empty.
	PHPVersion string

	overrides map[string]override
	libraries map[string]bool
}

type override struct {
	name    string
	version string
	disable bool
}

// Find returns the first package with a name, as findPackage(name, '*') does.
func (r *Repository) Find(name string) *packages.Package {
	for _, p := range r.Packages {
		if p.Name() == name {
			return p
		}
	}
	return nil
}

// IsDisabled reports whether config.platform disables a package.
func (r *Repository) IsDisabled(name string) bool {
	return slices.ContainsFunc(r.Disabled, func(p *packages.Package) bool { return p.Name() == name })
}

// New builds the platform repository from probed facts and config.platform overrides, which may be nil.
func New(facts *Facts, overrides *phpjson.Array) (*Repository, error) {
	r := &Repository{overrides: map[string]override{}, libraries: map[string]bool{}}
	// Overrides are keyed by lowercase name: a later spelling replaces an earlier one in its place.
	var order []string
	for _, key := range overrides.Keys() {
		name := key.String()
		value, _ := overrides.Get(key)
		o := override{name: name}
		switch v := value.(type) {
		case string:
			o.version = v
		case bool:
			if v {
				return nil, fmt.Errorf("config.platform.%s should be a string or false, but got bool true", name)
			}
			if name == "php" {
				return nil, errors.New("config.platform.php cannot be set to false as you cannot disable php entirely.")
			}
			o.disable = true
		default:
			return nil, fmt.Errorf("config.platform.%s should be a string or false, but got %s %s", name, debugType(value), varExport(value, ""))
		}
		key := asciiLower(name)
		if _, seen := r.overrides[key]; !seen {
			order = append(order, key)
		}
		r.overrides[key] = o
	}

	for _, key := range order {
		o := r.overrides[key]
		if !packages.IsPlatformPackage(o.name) {
			return nil, errors.New("Invalid platform package name in config.platform: " + o.name)
		}
		if !o.disable {
			if _, err := r.addOverridden(o, ""); err != nil {
				return nil, err
			}
		}
	}
	if err := r.initialize(facts); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Repository) initialize(facts *Facts) error {
	for _, p := range []struct{ name, version, description string }{
		{"composer", ComposerVersion, "Composer package"},
		{"composer-plugin-api", PluginAPIVersion, "The Composer Plugin API"},
		{"composer-runtime-api", RuntimeAPIVersion, "The Composer Runtime API"},
	} {
		normalized, err := version.Normalize(p.version)
		if err != nil {
			return err
		}
		if err := r.add(newPackage(p.name, normalized, p.version, p.description)); err != nil {
			return err
		}
	}

	rt := phpRuntime{facts}
	pretty, normalized, err := normalizeRuntimeVersion(phpjson.ToString(rt.constant("PHP_VERSION")))
	if err != nil {
		return err
	}
	flavors := []struct {
		name, description string
		present           bool
	}{
		{"php", "The PHP interpreter", true},
		{"php-debug", "The PHP interpreter, with debugging symbols", phpjson.Truthy(rt.constant("PHP_DEBUG"))},
		{"php-zts", "The PHP interpreter, with Zend Thread Safety", rt.hasConstant("PHP_ZTS") && phpjson.Truthy(rt.constant("PHP_ZTS"))},
		{"php-64bit", "The PHP interpreter, 64bit", rt.constant("PHP_INT_SIZE") == int64(8)},
		// AF_INET6 needs ext-sockets, but PHP may support IPv6 without it.
		{"php-ipv6", "The PHP interpreter, with IPv6 support", rt.hasConstant("AF_INET6") || facts.InetPton},
	}
	for _, flavor := range flavors {
		if !flavor.present {
			continue
		}
		if err := r.add(newPackage(flavor.name, normalized, pretty, flavor.description)); err != nil {
			return err
		}
	}

	for _, name := range facts.Extensions {
		if name == "standard" || name == "Core" {
			continue
		}
		extensionVersion, ok := facts.ExtensionVersions[name]
		if !ok {
			extensionVersion = "0"
		}
		if err := r.addExtension(name, extensionVersion); err != nil {
			return err
		}
	}
	for _, name := range facts.Extensions {
		if err := r.addLibraries(rt, name); err != nil {
			return err
		}
	}

	if facts.HHVMVersion != nil && phpjson.Truthy(*facts.HHVMVersion) {
		pretty, normalized, err := normalizeRuntimeVersion(*facts.HHVMVersion)
		if err != nil {
			return err
		}
		return r.add(newPackage("hhvm", normalized, pretty, "The HHVM Runtime (64bit)"))
	}
	return nil
}

var runtimeVersionSuffix = regexp.MustCompile(`^([^~+-]+).*$`)

// normalizeRuntimeVersion drops a distribution suffix such as "-1+ubuntu" when the version needs it.
func normalizeRuntimeVersion(pretty string) (string, string, error) {
	if normalized, err := version.Normalize(pretty); err == nil {
		return pretty, normalized, nil
	}
	pretty = runtimeVersionSuffix.ReplaceAllString(pretty, "$1")
	normalized, err := version.Normalize(pretty)
	return pretty, normalized, err
}

// add is PlatformRepository::addPackage: overridden packages keep the override, and with php overridden
// every php-* package takes its version.
func (r *Repository) add(p *packages.Package) error {
	if o, ok := r.overrides[p.Name()]; ok {
		if o.disable {
			description := *p.Description + ". <warning>Package disabled via config.platform</warning>"
			p.Description = &description
			p.Extra = platformExtra()
			r.Disabled = append(r.Disabled, p)
			return nil
		}
		appendActual(r.Find(p.Name()), p)
		return nil
	}
	if o, ok := r.overrides["php"]; ok && strings.HasPrefix(p.Name(), "php-") {
		overrider, err := r.addOverridden(o, p.PrettyName())
		if err != nil {
			return err
		}
		appendActual(overrider, p)
		return nil
	}
	r.Packages = append(r.Packages, p)
	return nil
}

func appendActual(overrider, actual *packages.Package) {
	text := "actual: " + actual.PrettyVersion()
	if actual.Version() == overrider.Version() {
		text = "same as actual"
	}
	description := *overrider.Description + ", " + text
	overrider.Description = &description
}

func (r *Repository) addOverridden(o override, name string) (*packages.Package, error) {
	normalized, err := version.Normalize(o.version)
	if err != nil {
		return nil, err
	}
	if name == "" {
		name = o.name
	}
	p := newPackage(name, normalized, o.version, "Package overridden via config.platform")
	p.Extra = platformExtra()
	r.Packages = append(r.Packages, p)
	if p.Name() == "php" {
		parts := strings.Split(p.Version(), ".")
		r.PHPVersion = strings.Join(parts[:min(3, len(parts))], ".")
	}
	return p, nil
}

var leadingVersion = regexp.MustCompile(`^(\d+\.\d+\.\d+(?:\.\d+)?)`)

func (r *Repository) addExtension(name, pretty string) error {
	extra := ""
	normalized, err := version.Normalize(pretty)
	if err != nil {
		extra = " (actual version: " + pretty + ")"
		if m := leadingVersion.FindStringSubmatch(pretty); m != nil {
			pretty = m[1]
		} else {
			pretty = "0"
		}
		if normalized, err = version.Normalize(pretty); err != nil {
			return err
		}
	}
	ext := newPackage("ext-"+strings.ReplaceAll(asciiLower(name), " ", "-"), normalized, pretty, "The "+name+" PHP extension"+extra)
	ext.Type = "php-ext"
	if name == "uuid" {
		ext.SetLinks(packages.Replace, packages.Links{pinnedLink(ext.Name(), "lib-uuid", normalized, pretty, packages.Replace)})
	}
	return r.add(ext)
}

// addLibrary adds lib-<name> once, if its version normalizes and the name is a valid platform package.
func (r *Repository) addLibrary(name string, pretty any, description string, replaces, provides []string) error {
	if pretty == nil {
		return nil
	}
	prettyVersion := phpjson.ToString(pretty)
	normalized, ok := normalizes(prettyVersion)
	if !ok {
		return nil
	}
	libName := "lib-" + name
	// A glitch in an info parser must not become a bogus package name (composer/composer#12615).
	if !packages.IsPlatformPackage(libName) || r.libraries[libName] {
		return nil
	}
	r.libraries[libName] = true
	if description == "" {
		description = "The " + name + " library"
	}
	lib := newPackage(libName, normalized, prettyVersion, description)
	var replaceLinks, provideLinks packages.Links
	for _, target := range replaces {
		replaceLinks = replaceLinks.Set(pinnedLink(libName, "lib-"+asciiLower(target), normalized, prettyVersion, packages.Replace))
	}
	for _, target := range provides {
		provideLinks = provideLinks.Set(pinnedLink(libName, "lib-"+asciiLower(target), normalized, prettyVersion, packages.Provide))
	}
	lib.SetLinks(packages.Replace, replaceLinks)
	lib.SetLinks(packages.Provide, provideLinks)
	return r.add(lib)
}

// normalizes reports a version's normalized form, and whether it has one.
func normalizes(pretty string) (string, bool) {
	normalized, err := version.Normalize(pretty)
	return normalized, err == nil
}

func newPackage(name, normalized, pretty, description string) *packages.Package {
	p := packages.New(packages.KindComplete, name, normalized, pretty)
	p.Description = &description
	return p
}

func pinnedLink(source, target, normalized, pretty, linkType string) *packages.Link {
	return packages.NewLink(source, target, version.NewSingle(version.OpEQ, normalized), linkType, pretty)
}

func platformExtra() *phpjson.Array {
	return phpjson.Pair("config.platform", true)
}

// runtime answers Composer's Runtime calls from the facts.
type phpRuntime struct{ facts *Facts }

func (rt phpRuntime) hasConstant(name string) bool { return rt.facts.Constants.Has(name) }

// constant is getConstant; nil for a constant the runtime does not define.
func (rt phpRuntime) constant(name string) any {
	v, _ := rt.facts.Constants.GetString(name)
	return v
}

func (rt phpRuntime) info(extension string) string {
	if info := rt.facts.ExtensionInfo[extension]; info != nil {
		return *info
	}
	return ""
}

func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}

func debugType(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case int64:
		return "int"
	case float64:
		return "float"
	case *phpjson.Array:
		return "array"
	}
	return "string"
}

// varExport is PHP's var_export for decoded JSON values.
func varExport(v any, indent string) string {
	switch v := v.(type) {
	case nil:
		return "NULL"
	case bool:
		return strconv.FormatBool(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		s := phpjson.FormatFloat(v, true)
		if !strings.ContainsAny(s, ".EN") {
			s += ".0"
		}
		return s
	case string:
		return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\x00", `' . "\0" . '`).Replace(v) + "'"
	case *phpjson.Array:
		var b strings.Builder
		b.WriteString("array (\n")
		for _, key := range v.Keys() {
			value, _ := v.Get(key)
			b.WriteString(indent + "  ")
			if key.IsInt() {
				b.WriteString(key.String())
			} else {
				b.WriteString(varExport(key.String(), ""))
			}
			b.WriteString(" => ")
			if _, nested := value.(*phpjson.Array); nested {
				b.WriteString("\n" + indent + "  " + varExport(value, indent+"  "))
			} else {
				b.WriteString(varExport(value, indent+"  "))
			}
			b.WriteString(",\n")
		}
		b.WriteString(indent + ")")
		return b.String()
	}
	return ""
}
