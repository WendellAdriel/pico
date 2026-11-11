package repository

import (
	"errors"
	"os"
	"regexp"
	"strings"
	"syscall"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/transport"
)

// Named is a repository with the name RepositoryFactory gives it.
type Named struct {
	Name string
	Repo Repository
}

var httpPrefix = regexp.MustCompile(`^[hH][tT][tT][pP][sS]?://`)

// ConfigFromString is RepositoryFactory::configFromString: a repository configuration from an http
// URL, a .json file, or a JSON object. A .json file that is not a composer repository becomes a
// "filesystem" repository when allowFilesystem is set, with its path under "json".
func ConfigFromString(repository string, allowFilesystem bool) (*phpjson.Array, error) {
	config := phpjson.NewArray()
	switch {
	case strings.HasPrefix(strings.ToLower(repository), "http"):
		config.SetString("type", "composer")
		config.SetString("url", repository)
	case jsonExtension(repository):
		data, err := readRepositoryJSON(repository)
		if err != nil {
			return nil, err
		}
		if phpjson.Truthy(get(data, "packages")) || phpjson.Truthy(get(data, "includes")) || phpjson.Truthy(get(data, "provider-includes")) {
			real, _ := fsutil.Realpath(repository)
			config.SetString("type", "composer")
			config.SetString("url", "file://"+strings.ReplaceAll(real, `\`, "/"))
		} else if allowFilesystem {
			config.SetString("type", "filesystem")
			config.SetString("json", repository)
		} else {
			return nil, &ArgumentError{"Invalid repository URL (" + repository + ") given. This file does not contain a valid composer repository."}
		}
	case strings.HasPrefix(repository, "{"):
		parsed, err := jsonfile.ParseJSON(repository, "")
		if err != nil {
			return nil, err
		}
		decoded, _ := parsed.(*phpjson.Array)
		return decoded, nil
	default:
		return nil, &ArgumentError{"Invalid repository url (" + transport.Sanitize(repository) + ") given. Has to be a .json file, an http url or a JSON object."}
	}
	return config, nil
}

// jsonExtension is pathinfo($path, PATHINFO_EXTENSION) === "json".
func jsonExtension(path string) bool {
	base := path[strings.LastIndexAny(path, `/`)+1:]
	dot := strings.LastIndexByte(base, '.')
	return dot >= 0 && base[dot+1:] == "json"
}

// readRepositoryJSON reads a local .json file as JsonFile does through the HTTP downloader.
func readRepositoryJSON(path string) (*phpjson.Array, error) {
	content, err := os.ReadFile(path) // #nosec G304 -- a repository file the user named.
	if err != nil {
		reason := err.Error()
		var errno syscall.Errno
		if errors.As(err, &errno) {
			reason = errno.Error()
			reason = strings.ToUpper(reason[:1]) + reason[1:]
		}
		return nil, errors.New(`The "` + transport.Sanitize(path) + `" file could not be downloaded: Failed to open stream: ` + reason)
	}
	parsed, err := jsonfile.ParseJSON(string(content), path)
	if err != nil {
		return nil, err
	}
	data, _ := parsed.(*phpjson.Array)
	return data, nil
}

// FromString is RepositoryFactory::fromString.
func FromString(m *Manager, repository string, allowFilesystem bool) (Repository, error) {
	config, err := ConfigFromString(repository, allowFilesystem)
	if err != nil {
		return nil, err
	}
	repos, err := CreateRepos(m, phpjson.List(config))
	if err != nil {
		return nil, err
	}
	return repos[0].Repo, nil
}

// DefaultRepos creates the repositories config lists, Packagist included unless disabled.
func DefaultRepos(m *Manager) ([]Named, error) {
	return CreateRepos(m, m.config.Repositories())
}

// CreateRepos is RepositoryFactory::createRepos: one repository per definition, named by its key, or
// by its url without the scheme for list entries, with "2" appended until the name is unique.
func CreateRepos(m *Manager, configs *phpjson.Array) ([]Named, error) {
	var repos []Named
	taken := map[string]bool{}
	for _, key := range configs.Keys() {
		value, _ := configs.Get(key)
		index := key.String()
		if _, ok := value.(string); ok {
			return nil, errors.New(`"repositories" should be an array of repository definitions, only a single repository was given`)
		}
		config, ok := value.(*phpjson.Array)
		if !ok {
			return nil, errors.New(`Repository "` + index + `" (` + phpjson.MustEncode(value, 0) + `) should be an array, ` + phpjson.DebugType(value) + " given")
		}
		if !config.Isset("type") {
			return nil, errors.New(`Repository "` + index + `" (` + phpjson.MustEncode(config, 0) + `) must have a type defined`)
		}
		name := index
		if key.IsInt() && config.Isset("url") {
			name = httpPrefix.ReplaceAllString(phpjson.ToString(get(config, "url")), "")
		}
		for taken[name] {
			name += "2"
		}
		taken[name] = true
		typ := phpjson.ToString(get(config, "type"))
		var repo Repository
		var err error
		if typ == "filesystem" {
			path, isPath := get(config, "json").(string)
			if !isPath {
				return nil, errors.New(`Repository "` + index + `" of type "filesystem" needs the path of a JSON file`)
			}
			repo = NewFilesystem(path)
		} else {
			repo, err = m.CreateRepository(typ, config, index)
		}
		if err != nil {
			return nil, err
		}
		repos = append(repos, Named{Name: name, Repo: repo})
	}
	return repos, nil
}
