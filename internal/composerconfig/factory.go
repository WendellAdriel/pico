package composerconfig

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/authfile"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/jsonschema"
	"github.com/WendellAdriel/pico/internal/manifestname"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Output receives Composer's warnings and debug messages.
type Output interface {
	WriteErrorAt(v ui.Verbosity, message string)
}

// Factory loads configuration as Composer\Factory does.
type Factory struct {
	Env Env
	// Environ lists the environment, to find XDG_ variables. Nil means os.Environ.
	Environ func() []string
	// IO receives warnings. Without it, schema problems are errors.
	IO Output
}

// authConfigKeys are the settings auth.json files and COMPOSER_AUTH may set.
var authConfigKeys = []string{"bitbucket-oauth", "github-oauth", "gitlab-oauth", "gitlab-token", "http-basic", "bearer", "custom-headers", "client-certificate", "forgejo-token", "github-domains", "gitlab-domains", "forgejo-domains"}

func (f *Factory) warn(n ui.Notice) {
	if f.IO != nil {
		ui.Report(f.IO, ui.Normal, n)
	}
}

func (f *Factory) debug(message string) {
	if f.IO != nil {
		f.IO.WriteErrorAt(ui.Debug, message)
	}
}

// HomeDir is Factory::getHomeDir: COMPOSER_HOME, or the platform's config directory.
func (f *Factory) HomeDir() (string, error) {
	if home, ok := f.Env.truthy("COMPOSER_HOME"); ok {
		return home, nil
	}
	if isWindows() {
		appData, ok := f.Env.truthy("APPDATA")
		if !ok {
			return "", errors.New("The APPDATA or COMPOSER_HOME environment variable must be set for Pico to run correctly")
		}
		return strings.TrimRight(strings.ReplaceAll(appData, `\`, "/"), "/") + "/Composer", nil
	}
	userDir, err := f.userDir()
	if err != nil {
		return "", err
	}
	var dirs []string
	if f.useXdg() {
		xdgConfig, ok := f.Env.truthy("XDG_CONFIG_HOME")
		if !ok {
			xdgConfig = userDir + "/.config"
		}
		dirs = append(dirs, xdgConfig+"/composer")
	}
	dirs = append(dirs, userDir+"/.composer")
	for _, dir := range dirs {
		if fsutil.IsDir(dir) {
			return dir, nil
		}
	}
	return dirs[0], nil
}

func (f *Factory) cacheDir(home string) (string, error) {
	if dir, ok := f.Env.truthy("COMPOSER_CACHE_DIR"); ok {
		return dir, nil
	}
	if homeEnv, ok := f.Env.truthy("COMPOSER_HOME"); ok {
		return homeEnv + "/cache", nil
	}
	if isWindows() {
		dir := home + "/cache"
		if local, ok := f.Env.truthy("LOCALAPPDATA"); ok {
			dir = local + "/Composer"
		}
		return strings.TrimRight(strings.ReplaceAll(dir, `\`, "/"), "/"), nil
	}
	userDir, err := f.userDir()
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "darwin" {
		macCache := userDir + "/Library/Caches/composer"
		if fsutil.IsDir(home+"/cache") && !fsutil.IsDir(macCache) {
			_ = os.Rename(home+"/cache", macCache)
		}
		return macCache, nil
	}
	if home == userDir+"/.composer" && fsutil.IsDir(home+"/cache") {
		return home + "/cache", nil
	}
	if f.useXdg() {
		xdgCache, ok := f.Env.truthy("XDG_CACHE_HOME")
		if !ok {
			xdgCache = userDir + "/.cache"
		}
		return xdgCache + "/composer", nil
	}
	return home + "/cache", nil
}

func (f *Factory) dataDir(home string) (string, error) {
	if homeEnv, ok := f.Env.truthy("COMPOSER_HOME"); ok {
		return homeEnv, nil
	}
	if isWindows() {
		return strings.ReplaceAll(home, `\`, "/"), nil
	}
	userDir, err := f.userDir()
	if err != nil {
		return "", err
	}
	if home != userDir+"/.composer" && f.useXdg() {
		xdgData, ok := f.Env.truthy("XDG_DATA_HOME")
		if !ok {
			xdgData = userDir + "/.local/share"
		}
		return xdgData + "/composer", nil
	}
	return home, nil
}

func (f *Factory) useXdg() bool {
	environ := f.Environ
	if environ == nil {
		environ = os.Environ
	}
	for _, kv := range environ() {
		if strings.HasPrefix(kv, "XDG_") {
			return true
		}
	}
	return fsutil.IsDir("/etc/xdg")
}

func (f *Factory) userDir() (string, error) {
	home, ok := f.Env.truthy("HOME")
	if !ok {
		return "", errors.New("The HOME or COMPOSER_HOME environment variable must be set for Pico to run correctly")
	}
	return strings.TrimRight(strings.ReplaceAll(home, `\`, "/"), "/"), nil
}

// CreateConfig is Factory::createConfig: defaults, the global config.json and auth.json, and COMPOSER_AUTH.
func (f *Factory) CreateConfig(cwd string) (*Config, error) {
	config := New(f.Env, true, cwd)
	home, err := f.HomeDir()
	if err != nil {
		return nil, err
	}
	cacheDir, err := f.cacheDir(home)
	if err != nil {
		return nil, err
	}
	dataDir, err := f.dataDir(home)
	if err != nil {
		return nil, err
	}
	dirs := phpjson.NewArray()
	dirs.SetString("home", home)
	dirs.SetString("cache-dir", cacheDir)
	dirs.SetString("data-dir", dataDir)
	if err := config.Merge(phpjson.Pair("config", dirs), SourceDefault); err != nil {
		return nil, err
	}

	homeDir, err := config.Get("home", 0)
	if err != nil {
		return nil, err
	}
	file := jsonfile.New(homeDir.(string) + "/config.json")
	if file.Exists() {
		f.debug("Loading config file " + file.Path)
		if err := f.validate(file, jsonschema.Lax); err != nil {
			return nil, err
		}
		data, err := file.Read()
		if err != nil {
			return nil, err
		}
		if err := config.Merge(data, file.Path); err != nil {
			return nil, err
		}
	}
	config.Source = jsonfile.NewConfigSource(file, false)

	if err := f.protectDirs(config); err != nil {
		return nil, err
	}

	file = jsonfile.New(homeDir.(string) + "/auth.json")
	if file.Exists() {
		f.debug("Loading config file " + file.Path)
		if err := f.validate(file, jsonschema.Auth); err != nil {
			return nil, err
		}
		data, err := file.Read()
		if err != nil {
			return nil, err
		}
		if err := config.Merge(phpjson.Pair("config", data), file.Path); err != nil {
			return nil, err
		}
	}
	config.AuthSource = jsonfile.NewConfigSource(file, true)
	if err := f.loadAuthEnv(config); err != nil {
		return nil, err
	}
	return config, nil
}

// protectDirs writes the .htaccess files Composer keeps in its home, cache and data directories.
func (f *Factory) protectDirs(config *Config) error {
	protect, err := config.Get("htaccess-protect", 0)
	if err != nil || protect != true {
		return err
	}
	for _, key := range []string{"home", "cache-dir", "data-dir"} {
		dir, err := config.Get(key, 0)
		if err != nil {
			return err
		}
		path := dir.(string) + "/.htaccess"
		if _, err := os.Lstat(path); err == nil {
			continue
		}
		if !fsutil.IsDir(dir.(string)) {
			_ = os.MkdirAll(dir.(string), 0o777) // #nosec G301 -- Composer's mode; the umask applies.
		}
		_ = os.WriteFile(path, []byte("Deny from all"), 0o666) // #nosec G306 -- Composer's mode; the umask applies.
	}
	return nil
}

// validate checks a file against the schema and turns violations into a warning, as
// Factory::validateJsonSchema does.
func (f *Factory) validate(file *jsonfile.File, mode jsonschema.Mode) error {
	return f.schemaWarning(file.ValidateSchema(mode))
}

func (f *Factory) schemaWarning(err error) error {
	var invalid *jsonfile.ValidationError
	if !errors.As(err, &invalid) {
		return err
	}
	message := invalid.Message + ", this may result in errors and should be resolved:" + newline + " - " + strings.Join(invalid.Errors, newline+" - ")
	if f.IO == nil {
		return errors.New(message)
	}
	body := make([]string, len(invalid.Errors))
	for i, problem := range invalid.Errors {
		body[i] = ui.Escape(problem)
	}
	f.warn(ui.Warning("<warning>"+message+"</>", ui.Escape(invalid.Message), body...))
	return nil
}

func (f *Factory) loadAuthEnv(config *Config) error {
	raw, ok := f.Env.Get("COMPOSER_AUTH")
	if !ok || raw == "" {
		return nil
	}
	data, err := phpjson.DecodeString(raw, false)
	if err != nil || data == nil {
		return errMalformedAuth
	}
	f.debug("Loading auth config from COMPOSER_AUTH")
	if err := f.schemaWarning(jsonfile.ValidateData("COMPOSER_AUTH", data, jsonschema.Auth)); err != nil {
		return err
	}
	assoc, _ := phpjson.DecodeString(raw, true)
	auth, ok := assoc.(*phpjson.Array)
	if !ok {
		return errMalformedAuth
	}
	return config.Merge(phpjson.Pair("config", f.filterAuth(auth, "COMPOSER_AUTH")), "COMPOSER_AUTH")
}

func (f *Factory) filterAuth(auth *phpjson.Array, source string) *phpjson.Array {
	out := auth.Clone()
	for _, k := range slices.Clone(auth.Keys()) {
		if k.IsInt() || !slices.Contains(authConfigKeys, k.String()) {
			f.warn(ui.Warning(`<warning>Ignoring the "`+k.String()+`" config set in `+source+", only authentication settings can be set there.</warning>",
				ui.Escape(k.String()+" ignored"), ui.Escape(source+" can only hold authentication settings.")))
			out.Delete(k)
		}
	}
	return out
}

// errMalformedAuth is Composer's error for a COMPOSER_AUTH that is not a JSON object.
var errMalformedAuth = errors.New("COMPOSER_AUTH environment variable is malformed, should be a valid JSON object")

// ComposerFile is Factory::getComposerFile: COMPOSER, or ./composer.json.
func ComposerFile(env Env) (string, error) {
	if value, ok := env.Get("COMPOSER"); ok {
		value = manifestname.Trim(value)
		if value != "" {
			if fsutil.IsDir(value) {
				return "", errors.New("The COMPOSER environment variable is set to " + value + " which is a directory, this variable should point to a composer.json or be left unset.")
			}
			// A YAML manifest generates the .json beside it, which is what Composer and Pico read.
			return manifestname.JSON(value), nil
		}
	}
	return "./composer.json", nil
}

// Project is the root package's composer.json and the configuration it resolves to.
type Project struct {
	Config *Config
	// Root is the decoded composer.json, or nil when it was given as data.
	Root *phpjson.Array
	// File is the composer.json path, empty when Root came from data.
	File string
}

// LoadProject loads the configuration of the project whose composer.json is at file, as the first half of
// Factory::createComposer does. fullLoad adds the instructions for creating a missing composer.json.
func (f *Factory) LoadProject(file, cwd string, fullLoad bool) (*Project, error) {
	manifest := jsonfile.New(file)
	if !manifest.Exists() {
		message := "Pico could not find the config file: " + file
		notice := ui.Failure("", ui.Escape("Can't find "+file))
		if file == "./composer.json" || file == "composer.json" {
			message = "Pico could not find a composer.json file in " + cwd
			notice = ui.Failure("", "No "+ui.Escape(ui.ManifestName())+" here", ui.Escape("Pico looked in "+cwd+"."))
		}
		instructions := ""
		if fullLoad {
			instructions = "To initialize a project, please create a composer.json file. See https://getcomposer.org/basic-usage"
			notice = notice.WithTry("<pico-name>pico init</pico-name> <pico-muted>starts a project</pico-muted>")
		}
		notice.Composer = message + newline + instructions
		return nil, notice.Err()
	}
	if err := manifest.ValidateSchema(jsonschema.Lax); err != nil {
		var invalid *jsonfile.ValidationError
		if errors.As(err, &invalid) {
			message := invalid.Message + ":" + newline + " - " + strings.Join(invalid.Errors, newline+" - ")
			return nil, &jsonfile.ValidationError{Message: message}
		}
		return nil, err
	}
	data, err := f.read(manifest)
	if err != nil {
		return nil, err
	}
	config, err := f.CreateConfig(cwd)
	if err != nil {
		return nil, err
	}
	root, _ := data.(*phpjson.Array)
	if settings, ok := phpjson.Path(root, "config").(*phpjson.Array); ok && settings.Isset("home") {
		f.warn(ui.Warning(`<warning>Ignoring the "home" config set in `+file+", use the COMPOSER_HOME env var to change it.</warning>",
			"home setting ignored", ui.Escape(file+" can't move Pico's home folder. Set COMPOSER_HOME instead.")))
		settings.DeleteString("home")
	}
	if err := config.Merge(data, file); err != nil {
		return nil, err
	}
	absolute, ok := fsutil.Realpath(file)
	if !ok {
		return nil, errors.New("Could not resolve " + file)
	}
	f.debug("Loading config file " + file + " (" + absolute + ")")
	config.Source = jsonfile.NewConfigSource(jsonfile.New(absolute), false)
	authFile := jsonfile.New(filepath.Dir(absolute) + "/auth.json")
	loadedYAML, err := f.loadPicoAuth(config, filepath.Join(filepath.Dir(absolute), authfile.FileName))
	if err != nil {
		return nil, err
	}
	// An auth.json that pico auth-export wrote for Composer holds the same credentials, so it needs no warning.
	if loadedYAML && authFile.Exists() && !authfile.IsExport(filepath.Dir(absolute)) {
		f.warn(ui.Warning("<warning>Ignoring "+authFile.Path+", as "+authfile.FileName+" holds this project's credentials.</warning>",
			"auth.json ignored", ui.Escape(authfile.FileName+" holds this project's credentials, so Pico does not read "+authFile.Path+
				". To keep auth.json for Composer, write it from "+authfile.FileName+" again.")).
			WithTry("pico auth-export", "Move what you still need from auth.json into "+authfile.FileName+", then delete auth.json"))
	}
	if !loadedYAML && authFile.Exists() {
		f.debug("Loading config file " + authFile.Path)
		if err := f.validate(authFile, jsonschema.Auth); err != nil {
			return nil, err
		}
		authData, err := f.read(authFile)
		if err != nil {
			return nil, err
		}
		auth, ok := authData.(*phpjson.Array)
		if !ok {
			return nil, errors.New(authFile.Path + " must contain a JSON object, " + typeName(authData) + " given")
		}
		if err := config.Merge(phpjson.Pair("config", f.filterAuth(auth, authFile.Path)), authFile.Path); err != nil {
			return nil, err
		}
		config.LocalAuthSource = jsonfile.NewConfigSource(authFile, true)
	}
	if err := f.loadAuthEnv(config); err != nil {
		return nil, err
	}
	return &Project{Config: config, Root: root, File: file}, nil
}

// loadPicoAuth merges pico.auth.yaml where Composer merges the project's auth.json, and reports whether
// the file exists.
func (f *Factory) loadPicoAuth(config *Config, path string) (bool, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- the project's credentials file.
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	f.debug("Loading config file " + path)
	auth, err := authfile.Read(data)
	if err != nil {
		return false, err
	}
	decoded, err := phpjson.Decode([]byte(phpjson.MustEncode(auth, 0)), false)
	if err != nil {
		return false, err
	}
	object, ok := decoded.(*phpjson.Array)
	if !ok {
		return true, nil // an empty file
	}
	return true, config.Merge(phpjson.Pair("config", object), path)
}

// read is JsonFile::read for a file that has an IO: it reports the path it reads in debug output.
func (f *Factory) read(file *jsonfile.File) (any, error) {
	if fsutil.IsReadable(file.Path) {
		info := ""
		if absolute, ok := fsutil.Realpath(file.Path); ok && absolute != file.Path {
			info = " (" + absolute + ")"
		}
		f.debug("Reading " + file.Path + info)
	}
	return file.Read()
}
