package repository

import (
	"context"
	"crypto/sha1" // #nosec G505 -- Composer's path references are SHA-1 hashes, not a security check.
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Path is PathRepository: packages read from local directories, which a glob pattern can name.
type Path struct {
	Array

	ctx        context.Context
	url        string
	repoConfig *phpjson.Array
	options    *phpjson.Array
	environ    []string
	io         transport.IO
}

var globChars = lazyregexp.New(`[*{}]`)

// NewPath configures a path repository. Git and version guessing run in environ.
func NewPath(ctx context.Context, repoConfig *phpjson.Array, io transport.IO, environ []string) (*Path, error) {
	if !repoConfig.Isset("url") {
		return nil, errors.New("You must specify the `url` configuration for the path repository")
	}
	env := composerconfig.Env(func(name string) (string, bool) { return gitutil.LookupEnv(environ, name) })
	url, err := env.ExpandPath(phpjson.ToString(get(repoConfig, "url")))
	if err != nil {
		return nil, err
	}
	options, _ := get(repoConfig, "options").(*phpjson.Array)
	if options == nil {
		options = phpjson.NewObject()
	} else {
		options = options.DeepClone()
	}
	if !options.Isset("relative") {
		options.SetString("relative", !isAbsolutePath(url))
	}
	r := &Path{ctx: ctx, url: url, repoConfig: repoConfig, options: options, environ: environ, io: io}
	r.owner, r.load = r, r.initialize
	return r, nil
}

// isAbsolutePath is Filesystem::isAbsolutePath.
func isAbsolutePath(path string) bool {
	return strings.HasPrefix(path, "/") || len(path) > 1 && path[1] == ':' || strings.HasPrefix(path, `\\`)
}

// Name is "path repo (<url>)", with the url as configured.
func (r *Path) Name() string {
	return "path repo (" + transport.Sanitize(phpjson.ToString(get(r.repoConfig, "url"))) + ")"
}

// Config is the repository's configuration.
func (r *Path) Config() *phpjson.Array { return r.repoConfig }

func (r *Path) urlMatches() []string {
	matches := fsutil.GlobDirs(r.url)
	for i, match := range matches {
		matches[i] = strings.TrimRight(strings.ReplaceAll(match, string(filepath.Separator), "/"), "/")
	}
	return matches
}

func (r *Path) initialize() error {
	matches := r.urlMatches()
	if len(matches) == 0 {
		if globChars.MatchString(r.url) {
			url := r.url
			for globChars.MatchString(url) {
				url = filepath.Dir(url)
			}
			if info, err := os.Stat(url); err == nil && info.IsDir() {
				return nil
			}
		}
		return errors.New("The `url` supplied for the path (" + transport.Sanitize(r.url) + ") repository does not exist")
	}
	git := gitutil.New(r.ctx, r.environ)
	for _, url := range matches {
		if err := r.loadDirectory(git, url); err != nil {
			return err
		}
	}
	return nil
}

func (r *Path) loadDirectory(git *gitutil.Git, url string) error {
	real, _ := fsutil.Realpath(url)
	dir := real + string(filepath.Separator)
	composerFile := dir + "composer.json"
	data, err := os.ReadFile(composerFile) // #nosec G304 -- the configured repository path.
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	parsed, err := jsonfile.ParseJSON(string(data), composerFile)
	if err != nil {
		return err
	}
	config, ok := parsed.(*phpjson.Array)
	if !ok {
		return fmt.Errorf("Failed loading the package in %s", composerFile)
	}
	config.DeleteString("published-time")
	dist := phpjson.NewObject()
	dist.SetString("type", "path")
	dist.SetString("url", url)
	reference := "auto"
	if ref, set := r.options.GetString("reference"); set && ref != nil {
		reference = phpjson.ToString(ref)
	}
	switch reference {
	case "none":
		dist.SetString("reference", nil)
	case "config", "auto":
		sum := sha1.Sum([]byte(string(data) + phpjson.Serialize(r.options))) // #nosec G401 -- a cache key, as in Composer.
		dist.SetString("reference", hex.EncodeToString(sum[:]))
	}
	config.SetString("dist", dist)
	transportOptions := phpjson.NewObject()
	for _, key := range r.options.Keys() {
		if name := key.String(); name == "symlink" || name == "relative" {
			value, _ := r.options.Get(key)
			transportOptions.Set(key, value)
		}
	}
	config.SetString("transport-options", transportOptions)

	if name, ok := get(config, "name").(string); ok {
		if v := phpjson.Path(r.options, "versions", name); v != nil {
			config.SetString("version", v)
		}
	}
	if rootVersion, _ := gitutil.LookupEnv(r.environ, "COMPOSER_ROOT_VERSION"); !config.Isset("version") && phpjson.Truthy(rootVersion) {
		ref1, _, ok1 := git.Run(r.ctx, dir, "git", "rev-parse", "HEAD")
		if ok1 {
			if ref2, _, ok2 := git.Run(r.ctx, "", "git", "rev-parse", "HEAD"); ok2 && ref1 == ref2 {
				config.SetString("version", packages.RootVersionFromEnv(rootVersion))
			}
		}
	}
	command := git.RevListCommand(append([]string{"-n1", "--format=%H", "HEAD"}, git.NoShowSignatureFlags()...)...)
	if info, err := os.Stat(dir + string(filepath.Separator) + ".git"); reference == "auto" && err == nil && info.IsDir() {
		// Reading the local HEAD must not fetch missing objects from a promisor remote.
		local := *git
		local.Environ = gitutil.SetEnv(git.Environ, "GIT_NO_LAZY_FETCH", "1")
		if output, _, ok := local.Run(r.ctx, dir, command...); ok {
			dist.SetString("reference", strings.Trim(git.ParseRevListOutput(output), " \t\n\r\x00\x0B"))
		}
	}

	loader := packages.Loader{LoadOptions: true}
	if !config.Isset("version") {
		guesser := packages.Guesser{Environ: r.environ, Warn: func(n ui.Notice) { ui.Report(r.io, ui.Normal, n) }}
		data, err := guesser.Guess(r.ctx, config, dir)
		if err != nil {
			return err
		}
		if data != nil && phpjson.Truthy(data.PrettyVersion) {
			if data.FeaturePrettyVersion != "" && data.FeaturePrettyVersion != "0" {
				config.SetString("version", data.FeaturePrettyVersion)
				pkg, err := loader.Load(config, packages.KindComplete)
				if err != nil {
					return err
				}
				if err := r.AddPackage(pkg); err != nil {
					return err
				}
			}
			config.SetString("version", data.PrettyVersion)
		} else {
			config.SetString("version", "dev-main")
		}
	}
	pkg, err := loader.Load(config, packages.KindComplete)
	if err != nil {
		return &LoadError{Message: "Failed loading the package in " + composerFile, Err: err}
	}
	return r.AddPackage(pkg)
}

// LoadError keeps Composer's message and carries the loader's error as the previous exception.
type LoadError struct {
	Message string
	Err     error
}

func (e *LoadError) Error() string { return e.Message }

func (e *LoadError) Unwrap() error { return e.Err }
