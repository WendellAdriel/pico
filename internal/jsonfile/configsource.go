package jsonfile

import (
	"errors"
	"os"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/jsonschema"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// ConfigSource edits composer.json, config.json or auth.json as JsonConfigSource does: a textual edit
// when the manipulator can make it, otherwise a rewrite of the decoded file, then a schema check that
// reverts the file on failure.
type ConfigSource struct {
	file *File
	auth bool
}

// NewConfigSource edits file; auth selects auth.json's layout, where auth keys sit at the root.
func NewConfigSource(file *File, auth bool) *ConfigSource {
	return &ConfigSource{file: file, auth: auth}
}

// Name is the file's path.
func (s *ConfigSource) Name() string {
	return s.file.Path
}

// AddRepository adds or replaces a repository; false disables it.
func (s *ConfigSource) AddRepository(name string, config any, appendItem bool) error {
	return s.manipulate(func(m *Manipulator) (bool, error) {
		return m.AddRepository(name, config, appendItem)
	}, func(root *phpjson.Array) error {
		repositories := repositoriesAsList(root)
		if config == false {
			if repositories != nil {
				for _, k := range repositories.Keys() {
					repository, _ := repositories.Get(k)
					if repoName, ok := phpjson.Path(repository, "name").(string); ok && repoName == name {
						repositories.Set(k, assoc(name, false))
						return nil
					}
					if isDisabled(repository, name) {
						return nil
					}
				}
			} else {
				repositories = phpjson.NewArray()
				root.SetString("repositories", repositories)
			}
			repositories.Append(assoc(name, false))
			return nil
		}
		config = namedRepository(name, config)
		kept := keptRepositories(repositories, func(any) bool { return true })
		if appendItem {
			kept.Append(config)
		} else {
			kept = phpjson.Merge(phpjson.List(config), kept)
		}
		root.SetString("repositories", kept)
		return nil
	})
}

// InsertRepository adds a repository at an offset from the reference repository.
func (s *ConfigSource) InsertRepository(name string, config any, referenceName string, offset int) error {
	return s.manipulate(func(m *Manipulator) (bool, error) {
		return m.InsertRepository(name, config, referenceName, offset)
	}, func(root *phpjson.Array) error {
		repositories := keptRepositories(repositoriesAsList(root), func(any) bool { return true })
		index := -1
		for i, repository := range repositories.Values() {
			if repoName, ok := phpjson.Path(repository, "name").(string); ok && repoName == referenceName {
				index = i
				break
			}
			if isDisabled(repository, referenceName) {
				index = i
				break
			}
		}
		if index < 0 {
			return errors.New(`The referenced repository "` + referenceName + `" does not exist.`)
		}
		root.SetString("repositories", splice(repositories, index+offset, namedRepository(name, config)))
		return nil
	})
}

// SetRepositoryURL changes the url of the named repository.
func (s *ConfigSource) SetRepositoryURL(name, url string) error {
	return s.manipulate(func(m *Manipulator) (bool, error) {
		return m.SetRepositoryURL(name, url)
	}, func(root *phpjson.Array) error {
		repositories, ok := phpjson.Path(root, "repositories").(*phpjson.Array)
		if !ok {
			return nil
		}
		for _, k := range repositories.Keys() {
			repository, _ := repositories.Get(k)
			repoName, named := phpjson.Path(repository, "name").(string)
			if (!k.IsInt() && k.String() == name) || (named && repoName == name) {
				entry, err := childArray(repositories, k.String())
				if err != nil {
					return err
				}
				entry.SetString("url", url)
				return nil
			}
		}
		return nil
	})
}

// RemoveRepository removes the named repository.
func (s *ConfigSource) RemoveRepository(name string) error {
	return s.manipulate(func(m *Manipulator) (bool, error) {
		return m.RemoveRepository(name)
	}, func(root *phpjson.Array) error {
		value, _ := root.GetString("repositories")
		repositories, _ := value.(*phpjson.Array)
		if repositories != nil && !repositories.IsList() && repositories.Has(name) {
			repositories.DeleteString(name)
		} else {
			repositories = keptRepositories(repositories, func(repository any) bool {
				repoName := phpjson.Path(repository, "name")
				return repoName != name && !isDisabled(repository, name)
			})
			root.SetString("repositories", repositories)
		}
		if repositories.Len() == 0 {
			root.DeleteString("repositories")
		}
		return nil
	})
}

var authSection = lazyregexp.New(`^(bitbucket-oauth|github-oauth|gitlab-oauth|gitlab-token|bearer|http-basic|custom-headers|forgejo-token|platform)\.`)

// AddConfigSetting sets a config key; in auth.json, auth keys live at the root.
func (s *ConfigSource) AddConfigSetting(name string, value any) error {
	return s.manipulate(func(m *Manipulator) (bool, error) {
		if s.auth {
			mainNode, key, _ := strings.Cut(name, ".")
			return m.AddSubNode(mainNode, key, value, true)
		}
		return m.AddConfigSetting(name, value)
	}, func(root *phpjson.Array) error {
		if authSection.MatchString(name) {
			key, host, _ := strings.Cut(name, ".")
			parent := root
			if !s.auth {
				var err error
				if parent, err = childArray(root, "config"); err != nil {
					return err
				}
			}
			section, err := childArray(parent, key)
			if err != nil {
				return err
			}
			section.SetString(host, value)
			return nil
		}
		if strings.HasPrefix(name, "policy.") {
			config, ok := phpjson.Path(root, "config").(*phpjson.Array)
			if !ok {
				config = phpjson.NewArray()
				root.SetString("config", config)
			}
			bits := strings.Split(name, ".")
			current := config
			for _, bit := range bits[:len(bits)-1] {
				next, ok := phpjson.Path(current, bit).(*phpjson.Array)
				if !ok {
					next = phpjson.NewArray()
					current.SetString(bit, next)
				}
				current = next
			}
			current.SetString(bits[len(bits)-1], value)
			return nil
		}
		config, err := childArray(root, "config")
		if err != nil {
			return err
		}
		config.SetString(name, value)
		return nil
	})
}

// RemoveConfigSetting removes a config key, dropping policy blocks that become empty.
func (s *ConfigSource) RemoveConfigSetting(name string) error {
	return s.manipulate(func(m *Manipulator) (bool, error) {
		if s.auth {
			mainNode, key, _ := strings.Cut(name, ".")
			return m.RemoveSubNode(mainNode, key)
		}
		return m.RemoveConfigSetting(name)
	}, func(root *phpjson.Array) error {
		if authSection.MatchString(name) {
			key, host, _ := strings.Cut(name, ".")
			path := []string{key}
			if !s.auth {
				path = []string{"config", key}
			}
			if section, ok := phpjson.Path(root, path...).(*phpjson.Array); ok {
				section.DeleteString(host)
			}
			return nil
		}
		if strings.HasPrefix(name, "policy.") {
			config, ok := phpjson.Path(root, "config").(*phpjson.Array)
			if !ok {
				return nil
			}
			bits := strings.Split(name, ".")
			current := config
			for _, bit := range bits[:len(bits)-1] {
				next, ok := phpjson.Path(current, bit).(*phpjson.Array)
				if !ok {
					return nil
				}
				current = next
			}
			current.DeleteString(bits[len(bits)-1])
			for parents := bits[:len(bits)-1]; len(parents) > 0; parents = parents[:len(parents)-1] {
				parent, ok := phpjson.Path(config, parents[:len(parents)-1]...).(*phpjson.Array)
				if !ok {
					break
				}
				leaf := parents[len(parents)-1]
				if value, ok := parent.GetString(leaf); ok && isEmptyArray(value) {
					parent.DeleteString(leaf)
					continue
				}
				break
			}
			return nil
		}
		if config, ok := phpjson.Path(root, "config").(*phpjson.Array); ok {
			config.DeleteString(name)
		}
		return nil
	})
}

var propertySection = lazyregexp.New(`^(suggest|extra|scripts)\.`)

var removablePropertySection = lazyregexp.New(`^(suggest|extra|scripts|autoload|autoload-dev)\.`)

// AddProperty sets a root property, or a nested suggest, extra or scripts entry.
func (s *ConfigSource) AddProperty(name string, value any) error {
	return s.manipulate(func(m *Manipulator) (bool, error) {
		return m.AddProperty(name, value)
	}, func(root *phpjson.Array) error {
		if !propertySection.MatchString(name) {
			root.SetString(name, value)
			return nil
		}
		bits := splitPropertyKey(name)
		current := root
		for _, bit := range bits[:len(bits)-1] {
			next, ok := phpjson.Path(current, bit).(*phpjson.Array)
			if !ok {
				next = phpjson.NewArray()
				current.SetString(bit, next)
			}
			current = next
		}
		current.SetString(bits[len(bits)-1], value)
		return nil
	})
}

// RemoveProperty removes a root property, or a nested entry.
func (s *ConfigSource) RemoveProperty(name string) error {
	return s.manipulate(func(m *Manipulator) (bool, error) {
		return m.RemoveProperty(name)
	}, func(root *phpjson.Array) error {
		if !removablePropertySection.MatchString(name) {
			root.DeleteString(name)
			return nil
		}
		bits := splitPropertyKey(name)
		parent, key := (*phpjson.Array)(nil), ""
		current := root
		for _, bit := range bits[:len(bits)-1] {
			next, ok := phpjson.Path(current, bit).(*phpjson.Array)
			if !ok {
				return nil
			}
			parent, key, current = current, bit, next
		}
		wasList := current.IsList()
		current.DeleteString(bits[len(bits)-1])
		switch {
		case wasList:
			parent.SetString(key, current.ArrayValues())
		case current.Len() == 0:
			parent.SetString(key, phpjson.NewObject())
		}
		return nil
	})
}

// AddLink sets a package link.
func (s *ConfigSource) AddLink(typ, name, value string) error {
	return s.manipulate(func(m *Manipulator) (bool, error) {
		return m.AddLink(typ, name, value, false)
	}, func(root *phpjson.Array) error {
		links, err := childArray(root, typ)
		if err != nil {
			return err
		}
		links.SetString(name, value)
		return nil
	})
}

// RemoveLink removes a package link and the section when it becomes empty.
func (s *ConfigSource) RemoveLink(typ, name string) error {
	return s.manipulate(func(m *Manipulator) (bool, error) {
		return m.RemoveLink(typ, name)
	}, func(root *phpjson.Array) error {
		links, ok := phpjson.Path(root, typ).(*phpjson.Array)
		if !ok || !links.Has(name) {
			return nil
		}
		links.DeleteString(name)
		if links.Len() == 0 {
			root.DeleteString(typ)
		}
		return nil
	})
}

func splitPropertyKey(key string) []string {
	mainNode, name, _ := strings.Cut(key, ".")
	if mainNode == "extra" || mainNode == "scripts" {
		first, rest, found := strings.Cut(name, ".")
		if found {
			return []string{mainNode, first, rest}
		}
		return []string{mainNode, first}
	}
	return []string{mainNode, name}
}

// childArray returns parent[key] as an array, creating it where PHP would autovivify one.
func childArray(parent *phpjson.Array, key string) (*phpjson.Array, error) {
	value, _ := parent.GetString(key)
	switch v := value.(type) {
	case *phpjson.Array:
		return v, nil
	case nil:
	case bool:
		if v {
			return nil, errors.New("Cannot use a scalar value as an array")
		}
	case string:
		if v != "" {
			return nil, errors.New("Cannot access offset of type string on string")
		}
	default:
		return nil, errors.New("Cannot use a scalar value as an array")
	}
	created := phpjson.NewArray()
	parent.SetString(key, created)
	return created, nil
}

// repositoriesAsList turns an object of repositories into a list as the fallbacks do, naming each entry
// after its key, and returns the list, or nil when there are no repositories.
func repositoriesAsList(root *phpjson.Array) *phpjson.Array {
	value, ok := root.GetString("repositories")
	repositories, isArray := value.(*phpjson.Array)
	if !ok || value == nil {
		return nil
	}
	if !isArray || repositories.IsList() {
		return repositories
	}
	list := phpjson.NewArray()
	for _, k := range repositories.Keys() {
		repository, _ := repositories.Get(k)
		entry, entryIsArray := repository.(*phpjson.Array)
		switch {
		case !k.IsInt() && entryIsArray:
			if !entry.Isset("name") {
				named := phpjson.NewArray()
				named.SetString("name", k.String())
				repository = phpjson.Union(named, entry)
			}
			list.Append(repository)
		case !k.IsInt():
			list.Append(assoc(k.String(), repository))
		default:
			list.Append(repository)
		}
	}
	root.SetString("repositories", list)
	return list
}

func keptRepositories(repositories *phpjson.Array, keep func(any) bool) *phpjson.Array {
	kept := phpjson.NewArray()
	if repositories == nil {
		return kept
	}
	for _, repository := range repositories.Values() {
		if keep(repository) {
			kept.Append(repository)
		}
	}
	return kept
}

// namedRepository adds the repository name to an array config that has none.
func namedRepository(name string, config any) any {
	arr, ok := config.(*phpjson.Array)
	if !ok || arr.Object || name == "" || arr.Isset("name") {
		return config
	}
	named := phpjson.NewArray()
	named.SetString("name", name)
	return phpjson.Union(named, arr)
}

// isDisabled reports whether repository is exactly [name => false].
func isDisabled(repository any, name string) bool {
	arr, ok := repository.(*phpjson.Array)
	if !ok || arr.Object || arr.Len() != 1 || arr.Keys()[0] != phpjson.StrKey(name) {
		return false
	}
	value, _ := arr.Get(arr.Keys()[0])
	return value == false
}

func isEmptyArray(v any) bool {
	arr, ok := v.(*phpjson.Array)
	return ok && !arr.Object && arr.Len() == 0
}

// splice inserts item at offset as array_splice does, clamping the offset to the list.
func splice(list *phpjson.Array, offset int, item any) *phpjson.Array {
	values := list.Values()
	if offset < 0 {
		offset = max(0, len(values)+offset)
	}
	offset = min(offset, len(values))
	out := phpjson.NewArray()
	for _, v := range values[:offset] {
		out.Append(v)
	}
	out.Append(item)
	for _, v := range values[offset:] {
		out.Append(v)
	}
	return out
}

// restoreEmptyObjects turns the empty arrays that must be objects back into objects before a rewrite.
func restoreEmptyObjects(root *phpjson.Array) {
	if policy, ok := phpjson.Path(root, "config", "policy").(*phpjson.Array); ok {
		for _, k := range policy.Keys() {
			if value, _ := policy.Get(k); isEmptyArray(value) {
				policy.Set(k, phpjson.NewObject())
			}
		}
		if policy.Len() == 0 {
			phpjson.Path(root, "config").(*phpjson.Array).SetString("policy", phpjson.NewObject())
		}
	}
	if config, ok := phpjson.Path(root, "config").(*phpjson.Array); ok {
		for _, prop := range []string{"platform", "http-basic", "bearer", "gitlab-token", "gitlab-oauth", "github-oauth", "custom-headers", "forgejo-token", "preferred-install"} {
			if value, _ := config.GetString(prop); isEmptyArray(value) {
				config.SetString(prop, phpjson.NewObject())
			}
		}
	}
	for _, section := range []string{"autoload", "autoload-dev"} {
		if autoload, ok := phpjson.Path(root, section).(*phpjson.Array); ok {
			for _, prop := range []string{"psr-0", "psr-4"} {
				if value, _ := autoload.GetString(prop); isEmptyArray(value) {
					autoload.SetString(prop, phpjson.NewObject())
				}
			}
		}
	}
	for _, prop := range []string{"require", "require-dev", "conflict", "provide", "replace", "suggest", "config", "autoload", "autoload-dev", "scripts", "scripts-descriptions", "scripts-aliases", "support"} {
		if value, _ := root.GetString(prop); isEmptyArray(value) {
			root.SetString(prop, phpjson.NewObject())
		}
	}
}

// manipulate is JsonConfigSource::manipulateJson.
func (s *ConfigSource) manipulate(edit func(*Manipulator) (bool, error), fallback func(*phpjson.Array) error) error {
	path := s.file.Path
	exists := s.file.Exists()
	var contents string
	switch {
	case exists:
		if !fsutil.IsWritable(path) {
			return errors.New(`The file "` + path + `" is not writable.`)
		}
		if !fsutil.IsReadable(path) {
			return errors.New(`The file "` + path + `" is not readable.`)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		contents = string(data)
	case s.auth:
		contents = "{\n}\n"
	default:
		contents = "{\n    \"config\": {\n    }\n}\n"
	}
	m, err := NewManipulator(contents)
	if err != nil {
		return err
	}
	ok, err := m.Apply(edit)
	if err != nil {
		return err
	}
	if ok {
		err = fsutil.SafeFilePutContents(path, []byte(m.Contents()), 0o600)
	} else {
		err = s.rewrite(fallback)
	}
	if err != nil {
		return err
	}
	if err := s.file.ValidateSchema(jsonschema.Lax); err != nil {
		var invalid *ValidationError
		if !errors.As(err, &invalid) {
			return err
		}
		_ = fsutil.SafeFilePutContents(path, []byte(contents), 0o600)
		return errors.New("Failed to update composer.json with a valid format, reverting to the original content. " +
			"Please report an issue to us with details (command you run and a copy of your composer.json). " +
			newline + strings.Join(invalid.Errors, newline))
	}
	if !exists {
		_ = os.Chmod(path, 0o600)
	}
	return nil
}

func (s *ConfigSource) rewrite(fallback func(*phpjson.Array) error) error {
	data, err := s.file.Read()
	if err != nil {
		return err
	}
	root, ok := data.(*phpjson.Array)
	if !ok {
		return errors.New("Cannot use a scalar value as an array")
	}
	if err := fallback(root); err != nil {
		return err
	}
	restoreEmptyObjects(root)
	return s.file.Write(root)
}
