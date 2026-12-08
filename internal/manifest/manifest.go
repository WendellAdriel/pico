// Package manifest converts between composer.json and pico.yaml. Each shorthand maps to one Composer form
// and anything else keeps Composer's key and shape, so the two files convert both ways with the same data.
package manifest

import (
	"fmt"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/manifestname"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/yamlfile"
)

// FileName is the default name of the YAML manifest.
const FileName = manifestname.DefaultYAML

// yamlOnly are the pico.yaml keys that replace Composer keys, which pico.yaml does not accept.
var yamlOnly = map[string]string{
	"php":              "require",
	"extensions":       "require",
	"dependencies":     "require",
	"dev-dependencies": "require-dev",
	"stability":        "minimum-stability",
	"dev-autoload":     "autoload-dev",
}

// ToYAML converts composer.json to pico.yaml. It fails only for a composer.json that uses one of
// pico.yaml's own key names, or a form pico.yaml would read back differently.
func ToYAML(composerJSON []byte) ([]byte, error) {
	root, err := phpjson.Parse(composerJSON)
	if err != nil {
		return nil, fmt.Errorf("composer.json: %w", err)
	}
	if root.Kind != '{' {
		return nil, fmt.Errorf("composer.json must hold a JSON object")
	}
	var out object
	for i, key := range root.Keys {
		value := root.Values[i]
		if _, ok := yamlOnly[key]; ok {
			return nil, fmt.Errorf("composer.json has a top-level %q key, which pico.yaml uses for %s", key, yamlOnly[key])
		}
		switch key {
		case "require":
			splitPlatform(&out, value)
		case "require-dev":
			out.set("dev-dependencies", value)
		case "minimum-stability":
			out.set("stability", value)
		case "autoload":
			out.set("autoload", hoistPSR4(value))
		case "autoload-dev":
			out.set("dev-autoload", hoistPSR4(value))
		case "repositories":
			out.set(key, shortRepositories(value))
		case "config":
			out.set(key, shortAllowPlugins(value))
		case "authors":
			out.set(key, shortAuthors(value))
		default:
			out.set(key, value)
		}
	}
	yaml := encodeYAML(out.ordered(yamlOrder))
	back, err := ToJSON(yaml)
	if err != nil {
		return nil, fmt.Errorf("composer.json cannot be written as pico.yaml: %w", err)
	}
	if err := sameManifest(composerJSON, back); err != nil {
		return nil, fmt.Errorf("composer.json cannot be written as pico.yaml: %w", err)
	}
	return yaml, nil
}

// ToJSON converts pico.yaml to the composer.json Composer reads, in Composer's usual key order and
// JsonFile::encode formatting.
func ToJSON(picoYAML []byte) ([]byte, error) {
	root, err := yamlfile.Parse(FileName, picoYAML)
	if err != nil {
		return nil, err
	}
	data := phpjson.Value{Kind: '{'}
	if root != nil {
		if data, err = fromNode(root); err != nil {
			return nil, err
		}
		if data.Kind != '{' {
			return nil, yamlfile.Errorf(FileName, root, "the manifest must be a mapping")
		}
	}
	var out, require object
	var emptyRequire *phpjson.Value // dependencies: {} keeps an explicitly empty require
	for i, key := range data.Keys {
		value := data.Values[i]
		if composerKey, ok := composerOnly[key]; ok {
			return nil, fmt.Errorf("%s: use %s instead of %s", FileName, composerKey, key)
		}
		switch key {
		case "php":
			require.set("php", linkValue(value))
		case "extensions":
			if err := expandExtensions(&require, value); err != nil {
				return nil, err
			}
		case "dependencies", "dev-dependencies", "conflict", "replace", "provide", "suggest":
			links := stringLinks(value)
			if key == "dev-dependencies" {
				out.set("require-dev", links)
				continue
			}
			if key != "dependencies" {
				out.set(key, links)
				continue
			}
			for j, name := range links.Keys {
				if slices.Contains(require.keys, name) {
					return nil, fmt.Errorf("%s: %s is required twice", FileName, name)
				}
				require.set(name, links.Values[j])
			}
			if len(links.Keys) == 0 {
				emptyRequire = &links
			}
		case "stability":
			out.set("minimum-stability", value)
		case "autoload":
			autoload, err := lowerPSR4(value)
			if err != nil {
				return nil, err
			}
			out.set("autoload", autoload)
		case "dev-autoload":
			autoload, err := lowerPSR4(value)
			if err != nil {
				return nil, err
			}
			out.set("autoload-dev", autoload)
		case "repositories":
			out.set(key, longRepositories(value))
		case "config":
			out.set(key, longAllowPlugins(value))
		case "authors":
			authors, err := longAuthors(value)
			if err != nil {
				return nil, err
			}
			out.set(key, authors)
		default:
			out.set(key, value)
		}
	}
	switch {
	case require.keys != nil:
		out.set("require", require.value())
	case emptyRequire != nil:
		out.set("require", *emptyRequire)
	}
	return append(phpjson.EncodePretty(out.ordered(jsonOrder)), '\n'), nil
}

var composerOnly = map[string]string{
	"require":           "php, extensions and dependencies",
	"require-dev":       "dev-dependencies",
	"minimum-stability": "stability",
	"autoload-dev":      "dev-autoload",
}

// splitPlatform splits require into php, extensions and dependencies only when require already has that
// order, since Composer's content hash depends on it. Any other order stays in dependencies.
func splitPlatform(out *object, require phpjson.Value) {
	if require.Kind != '{' || !platformFirst(require) {
		out.set("dependencies", require)
		return
	}
	extensions := phpjson.Value{Kind: '['}
	starred := true
	rest := phpjson.Value{Kind: '{'}
	for i, name := range require.Keys {
		value := require.Values[i]
		switch {
		case name == "php":
			out.set("php", value)
		case strings.HasPrefix(name, "ext-"):
			starred = starred && value.Text == "*"
			extensions.Keys, extensions.Values = append(extensions.Keys, strings.TrimPrefix(name, "ext-")), append(extensions.Values, value)
		default:
			rest.Keys, rest.Values = append(rest.Keys, name), append(rest.Values, value)
		}
	}
	if len(extensions.Keys) > 0 {
		extensions.Kind = '{'
		if starred {
			extensions = phpjson.Value{Kind: '['}
			for _, name := range require.Keys {
				if ext, ok := strings.CutPrefix(name, "ext-"); ok {
					extensions.Values = append(extensions.Values, phpjson.Value{Kind: '"', Text: ext})
				}
			}
		}
		out.set("extensions", extensions)
	}
	if len(rest.Keys) > 0 || len(require.Keys) == 0 {
		out.set("dependencies", rest)
	}
}

// platformFirst reports whether require reads php (if any), then ext-* entries, then everything else,
// with string constraints throughout.
func platformFirst(require phpjson.Value) bool {
	stage := 0 // 0: php may come, 1: extensions may come, 2: only packages
	for i, name := range require.Keys {
		if require.Values[i].Kind != '"' {
			return false
		}
		switch {
		case name == "php" && stage == 0:
			stage = 1
		case strings.HasPrefix(name, "ext-") && stage <= 1:
			stage = 1
		case name == "php" || strings.HasPrefix(name, "ext-"):
			return false
		default:
			stage = 2
		}
	}
	return true
}

func expandExtensions(require *object, extensions phpjson.Value) error {
	switch extensions.Kind {
	case '[':
		for _, item := range extensions.Values {
			if item.Kind != '"' {
				return fmt.Errorf("%s: extensions must list names, or map names to constraints", FileName)
			}
			require.set("ext-"+item.Text, phpjson.Value{Kind: '"', Text: "*"})
		}
	case '{':
		for i, name := range extensions.Keys {
			require.set("ext-"+name, linkValue(extensions.Values[i]))
		}
	default:
		return fmt.Errorf("%s: extensions must list names, or map names to constraints", FileName)
	}
	return nil
}

// stringLinks turns numbers in a map of package names to constraints into strings, so php: 8.2 means
// "8.2" as a constraint and not a float Composer would reject.
func stringLinks(links phpjson.Value) phpjson.Value {
	if links.Kind != '{' {
		return links
	}
	out := phpjson.Value{Kind: '{', Keys: links.Keys, Values: make([]phpjson.Value, len(links.Values))}
	for i, v := range links.Values {
		out.Values[i] = linkValue(v)
	}
	return out
}

func linkValue(v phpjson.Value) phpjson.Value {
	if v.Kind == '0' {
		return phpjson.Value{Kind: '"', Text: v.Text}
	}
	return v
}

// hoistPSR4 moves psr-4 entries into the autoload map itself when every prefix ends in a backslash, which
// no other autoload kind does. An empty or unusual prefix keeps the explicit psr-4 entry.
func hoistPSR4(autoload phpjson.Value) phpjson.Value {
	psr4, ok := autoload.Get("psr-4")
	if autoload.Kind != '{' || !ok || psr4.Kind != '{' || len(psr4.Keys) == 0 {
		return autoload
	}
	for _, prefix := range psr4.Keys {
		if !strings.HasSuffix(prefix, `\`) {
			return autoload
		}
	}
	out := phpjson.Value{Kind: '{', Keys: slices.Clone(psr4.Keys), Values: slices.Clone(psr4.Values)}
	for i, key := range autoload.Keys {
		if key != "psr-4" {
			out.Keys, out.Values = append(out.Keys, key), append(out.Values, autoload.Values[i])
		}
	}
	return out
}

func lowerPSR4(autoload phpjson.Value) (phpjson.Value, error) {
	if autoload.Kind != '{' {
		return autoload, nil
	}
	var psr4, rest object
	for i, key := range autoload.Keys {
		if strings.HasSuffix(key, `\`) {
			psr4.set(key, autoload.Values[i])
			continue
		}
		rest.set(key, autoload.Values[i])
	}
	if psr4.keys == nil {
		return autoload, nil
	}
	if explicit, ok := autoload.Get("psr-4"); ok {
		if explicit.Kind != '{' {
			return autoload, fmt.Errorf("%s: psr-4 must be a mapping", FileName)
		}
		for i, prefix := range explicit.Keys {
			if slices.Contains(psr4.keys, prefix) {
				return autoload, fmt.Errorf("%s: the PSR-4 prefix %s appears twice", FileName, prefix)
			}
			psr4.set(prefix, explicit.Values[i])
		}
		rest.remove("psr-4")
	}
	out := phpjson.Value{Kind: '{', Keys: []string{"psr-4"}, Values: []phpjson.Value{psr4.value()}}
	out.Keys, out.Values = append(out.Keys, rest.keys...), append(out.Values, rest.values...)
	return out, nil
}

// shortTypes are the repository types written as {type: url}; a composer repository is its URL alone.
var shortTypes = []string{"path", "vcs"}

func shortRepositories(repositories phpjson.Value) phpjson.Value {
	return mapItems(repositories, func(repo phpjson.Value) phpjson.Value {
		if repo.Kind != '{' || !slices.Equal(repo.Keys, []string{"type", "url"}) || repo.Values[0].Kind != '"' || repo.Values[1].Kind != '"' {
			return repo
		}
		switch kind := repo.Values[0].Text; {
		case kind == "composer":
			return repo.Values[1]
		case slices.Contains(shortTypes, kind):
			return phpjson.Value{Kind: '{', Keys: []string{kind}, Values: []phpjson.Value{repo.Values[1]}}
		}
		return repo
	})
}

func longRepositories(repositories phpjson.Value) phpjson.Value {
	return mapItems(repositories, func(repo phpjson.Value) phpjson.Value {
		switch {
		case repo.Kind == '"':
			return repository("composer", repo)
		case repo.Kind == '{' && len(repo.Keys) == 1 && slices.Contains(shortTypes, repo.Keys[0]) && repo.Values[0].Kind == '"':
			return repository(repo.Keys[0], repo.Values[0])
		}
		return repo
	})
}

func repository(kind string, url phpjson.Value) phpjson.Value {
	return phpjson.Value{Kind: '{', Keys: []string{"type", "url"}, Values: []phpjson.Value{{Kind: '"', Text: kind}, url}}
}

// mapItems applies f to each item of a list, or each value of a mapping keyed by repository name.
func mapItems(v phpjson.Value, f func(phpjson.Value) phpjson.Value) phpjson.Value {
	if v.Kind != '[' && v.Kind != '{' {
		return v
	}
	out := phpjson.Value{Kind: v.Kind, Keys: v.Keys, Values: make([]phpjson.Value, len(v.Values))}
	for i, item := range v.Values {
		out.Values[i] = f(item)
	}
	return out
}

// shortAllowPlugins lists allow-plugins when every entry is true; a false entry keeps the map.
func shortAllowPlugins(config phpjson.Value) phpjson.Value {
	return mapKey(config, "allow-plugins", func(plugins phpjson.Value) phpjson.Value {
		if plugins.Kind != '{' || len(plugins.Keys) == 0 {
			return plugins
		}
		list := phpjson.Value{Kind: '['}
		for i, name := range plugins.Keys {
			if plugins.Values[i].Kind != 't' {
				return plugins
			}
			list.Values = append(list.Values, phpjson.Value{Kind: '"', Text: name})
		}
		return list
	})
}

func longAllowPlugins(config phpjson.Value) phpjson.Value {
	return mapKey(config, "allow-plugins", func(plugins phpjson.Value) phpjson.Value {
		if plugins.Kind != '[' || len(plugins.Values) == 0 {
			return plugins
		}
		out := phpjson.Value{Kind: '{'}
		for _, item := range plugins.Values {
			out.Keys, out.Values = append(out.Keys, item.Text), append(out.Values, phpjson.Value{Kind: 't'})
		}
		return out
	})
}

func mapKey(v phpjson.Value, key string, f func(phpjson.Value) phpjson.Value) phpjson.Value {
	i := slices.Index(v.Keys, key)
	if v.Kind != '{' || i < 0 {
		return v
	}
	out := phpjson.Value{Kind: '{', Keys: v.Keys, Values: slices.Clone(v.Values)}
	out.Values[i] = f(v.Values[i])
	return out
}

// author reads "Name <email> (homepage)", each part after the name optional.
var author = lazyregexp.New(`^([^<>()]*[^<>()\s])(?: <([^<>]+)>)?(?: \(([^()]+)\))?$`)

var authorFields = []string{"name", "email", "homepage"}

func shortAuthors(authors phpjson.Value) phpjson.Value {
	return mapItems(authors, func(a phpjson.Value) phpjson.Value {
		if a.Kind != '{' || len(a.Keys) == 0 || a.Keys[0] != "name" {
			return a
		}
		fields := map[string]string{}
		next := 0
		for i, key := range a.Keys {
			at := slices.Index(authorFields[next:], key)
			if at < 0 || a.Values[i].Kind != '"' || a.Values[i].Text == "" {
				return a
			}
			next += at + 1
			fields[key] = a.Values[i].Text
		}
		text := fields["name"]
		if email := fields["email"]; email != "" {
			text += " <" + email + ">"
		}
		if homepage := fields["homepage"]; homepage != "" {
			text += " (" + homepage + ")"
		}
		if m := author.FindStringSubmatch(text); m == nil || m[1] != fields["name"] || m[2] != fields["email"] || m[3] != fields["homepage"] {
			return a
		}
		return phpjson.Value{Kind: '"', Text: text}
	})
}

func longAuthors(authors phpjson.Value) (phpjson.Value, error) {
	var bad string
	out := mapItems(authors, func(a phpjson.Value) phpjson.Value {
		if a.Kind != '"' {
			return a
		}
		m := author.FindStringSubmatch(a.Text)
		if m == nil {
			bad = a.Text
			return a
		}
		out := phpjson.Value{Kind: '{'}
		for i, key := range authorFields {
			if m[i+1] != "" {
				out.Keys, out.Values = append(out.Keys, key), append(out.Values, phpjson.Value{Kind: '"', Text: m[i+1]})
			}
		}
		return out
	})
	if bad != "" {
		return out, fmt.Errorf("%s: the author %q must read Name <email> (homepage)", FileName, bad)
	}
	return out, nil
}

// sameManifest checks that back has the same data as original apart from object key order, and the same
// content hash, which does depend on the order inside require and the other hashed keys.
func sameManifest(original, back []byte) error {
	a, _ := phpjson.Parse(original)
	b, err := phpjson.Parse(back)
	if err != nil {
		return err
	}
	if !sameData(a, b) {
		return fmt.Errorf("converting back gives different data")
	}
	hashA, errA := lock.ContentHash(original)
	hashB, errB := lock.ContentHash(back)
	if errA != nil || errB != nil || hashA != hashB {
		return fmt.Errorf("converting back changes the content hash")
	}
	return nil
}

// sameData compares two values, ignoring the order of object keys.
// SameData reports whether a and b hold the same data, whatever the order of their keys.
func SameData(a, b phpjson.Value) bool { return sameData(a, b) }

func sameData(a, b phpjson.Value) bool {
	if a.Kind != b.Kind || len(a.Values) != len(b.Values) {
		return false
	}
	switch a.Kind {
	case '{':
		for i, key := range a.Keys {
			j := slices.Index(b.Keys, key)
			if j < 0 || !sameData(a.Values[i], b.Values[j]) {
				return false
			}
		}
	case '[':
		for i := range a.Values {
			if !sameData(a.Values[i], b.Values[i]) {
				return false
			}
		}
	default:
		return a.Text == b.Text
	}
	return true
}

// object builds a JSON object while keeping insertion order.
type object struct {
	keys   []string
	values []phpjson.Value
}

func (o *object) set(key string, v phpjson.Value) {
	if i := slices.Index(o.keys, key); i >= 0 {
		o.values[i] = v
		return
	}
	o.keys, o.values = append(o.keys, key), append(o.values, v)
}

func (o *object) remove(key string) {
	if i := slices.Index(o.keys, key); i >= 0 {
		o.keys, o.values = slices.Delete(o.keys, i, i+1), slices.Delete(o.values, i, i+1)
	}
}

func (o object) value() phpjson.Value {
	return phpjson.Value{Kind: '{', Keys: o.keys, Values: o.values}
}

// ordered returns the object with keys in the given order first, then the others as they came.
func (o object) ordered(order []string) phpjson.Value {
	out := phpjson.Value{Kind: '{'}
	for _, key := range order {
		if i := slices.Index(o.keys, key); i >= 0 {
			out.Keys, out.Values = append(out.Keys, key), append(out.Values, o.values[i])
		}
	}
	for i, key := range o.keys {
		if !slices.Contains(order, key) {
			out.Keys, out.Values = append(out.Keys, key), append(out.Values, o.values[i])
		}
	}
	return out
}

// jsonOrder is Composer's usual composer.json order: the common keys first, then the schema's order.
var jsonOrder = []string{
	"name", "description", "type", "keywords", "license", "authors", "require", "require-dev", "autoload", "autoload-dev",
	"abandoned", "version", "default-branch", "non-feature-branches", "readme", "time", "homepage", "support", "funding",
	"source", "dist", "_comment", "replace", "conflict", "provide", "suggest", "repositories", "minimum-stability",
	"prefer-stable", "target-dir", "include-path", "bin", "archive", "php-ext", "config", "extra", "scripts",
	"scripts-descriptions", "scripts-aliases",
}

// yamlOrder is pico.yaml's order, in the groups encodeYAML separates with blank lines.
var yamlOrder = []string{
	"name", "description", "type", "license", "keywords", "version", "homepage", "readme", "time", "authors",
	"support", "funding", "abandoned", "default-branch", "non-feature-branches", "source", "dist", "_comment",
	"php", "extensions",
	"dependencies", "dev-dependencies", "replace", "conflict", "provide", "suggest",
	"stability", "prefer-stable",
	"autoload", "dev-autoload", "target-dir", "include-path", "bin", "archive", "php-ext",
	"repositories", "config", "scripts", "scripts-descriptions", "scripts-aliases", "extra",
}

// groups starts a new blank-line group at each of these keys.
var groups = []string{"php", "dependencies", "stability", "autoload", "repositories", "config", "scripts", "extra"}
