package cli

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// loadProject is requireComposer: the project in the working directory, or an error without one.
func (c *Context) loadProject(command string, frozen bool, facts func() (*platform.Facts, error)) (*project.Project, error) {
	file, err := composerconfig.ComposerFile(composerconfig.Env(c.Env.Getenv))
	if err != nil {
		return nil, err
	}
	return c.loadProjectFile(command, file, frozen, facts)
}

// loadProjectFile is Factory::create for the project whose composer.json is file.
func (c *Context) loadProjectFile(command, file string, frozen bool, facts func() (*platform.Facts, error)) (*project.Project, error) {
	p, err := c.openProject(command, file, frozen, facts)
	if err != nil {
		return p, err
	}
	return p, c.startPlugins(p)
}

// openProject is loadProjectFile without loading the plugins.
func (c *Context) openProject(command, file string, frozen bool, facts func() (*platform.Facts, error)) (*project.Project, error) {
	return c.openProjectIn(command, file, getwd(c.Env), frozen, facts)
}

// openProjectIn opens the project as if Pico ran in cwd. A project in COMPOSER_HOME is the global one, as
// Factory::createComposer decides.
func (c *Context) openProjectIn(command, file, cwd string, frozen bool, facts func() (*platform.Facts, error)) (*project.Project, error) {
	loaded, err := c.App.factory(c.IO, c.Env).LoadProject(file, cwd, true)
	if err != nil {
		return nil, err
	}
	opts := project.Options{
		Ctx: c.Ctx, IO: c.IO, Getenv: c.Env.Getenv, Environ: environOf(c.Env), Command: command, Frozen: frozen, PlatformFacts: facts,
		ScriptRun: c.scriptOptions(), Host: c.pluginHost(), GlobalProject: func() (*composerconfig.Project, error) { return c.globalProject(loaded.Config) },
		OpenProject: c.factoryProject(command), CreateConfig: c.createConfig,
	}
	if c.Env.DetachNotifications && c.Env.Executable != "" {
		opts.DetachNotifications = detachNotifications(c.Env.Executable, opts.Environ, notifyJob{File: file, Cwd: getwd(c.Env), Command: command})
	}
	p, err := project.Load(loaded, opts)
	if p != nil {
		c.loaded = append(c.loaded, p)
		p.Global = inComposerHome(loaded.Config, file)
	}
	return p, err
}

// factoryProject loads a composer.json for a plugin's Factory call, without plugins or a host of its own.
func (c *Context) factoryProject(command string) func(file, cwd string, full bool) (*project.Project, error) {
	return func(file, cwd string, full bool) (*project.Project, error) {
		loaded, err := c.App.factory(c.IO, c.Env).LoadProject(file, cwd, full)
		if err != nil {
			return nil, err
		}
		p, err := project.Load(loaded, project.Options{
			Ctx: c.Ctx, IO: c.IO, Getenv: c.Env.Getenv, Environ: environOf(c.Env), Command: command, ScriptRun: c.scriptOptions(),
			Partial: !full, OpenProject: c.factoryProject(command), CreateConfig: c.createConfig,
		})
		if err != nil {
			return nil, err
		}
		p.Global = inComposerHome(loaded.Config, file)
		if full {
			if err := p.PurgePackages(); err != nil {
				return nil, err
			}
		}
		return p, nil
	}
}

func (c *Context) createConfig(cwd string) (*composerconfig.Config, error) {
	return c.App.factory(c.IO, c.Env).CreateConfig(cwd)
}

// inComposerHome reports whether file is the global project's composer.json, as Factory::createComposer
// decides from the home setting of the config it loaded the project with.
func inComposerHome(config *composerconfig.Config, file string) bool {
	home, err := config.Get("home", 0)
	if err != nil {
		return false
	}
	dir, dirOK := fsutil.Realpath(filepath.Dir(file))
	real, homeOK := fsutil.Realpath(phpjson.ToString(home))
	return dirOK && homeOK && dir == real
}

// globalPluginProject loads the COMPOSER_HOME project and its plugins when there is no local project, as
// Factory::createGlobal does. It is nil when it fails to load, a missing composer.json included, which
// only shows in debug output.
func (c *Context) globalPluginProject(command string) *project.Project {
	c.initLoaded = true
	home, err := c.composerHome()
	if err != nil {
		return nil
	}
	p, err := c.openProjectIn(command, home+"/composer.json", home, false, nil)
	if err == nil {
		p.HostDir = getwd(c.Env)
		err = c.startPlugins(p)
	}
	if err != nil {
		c.IO.WriteErrorAt(ui.Debug, "Failed to initialize global composer: "+err.Error())
		return nil
	}
	return p
}

// composerHome is the home setting, where the global project lives.
func (c *Context) composerHome() (string, error) {
	config, err := c.App.factory(c.IO, c.Env).CreateConfig(getwd(c.Env))
	if err != nil {
		return "", err
	}
	home, err := config.Get("home", 0)
	return phpjson.ToString(home), err
}

// globalProject is the COMPOSER_HOME project whose plugins load with every project, nil without one. Its
// home comes from the config the project loaded with, as Factory::createGlobalComposer reads it.
func (c *Context) globalProject(config *composerconfig.Config) (*composerconfig.Project, error) {
	value, err := config.Get("home", 0)
	if err != nil {
		return nil, err
	}
	home := phpjson.ToString(value)
	file := home + "/composer.json"
	if !fsutil.Exists(file) {
		return nil, nil
	}
	return c.App.factory(c.IO, c.Env).LoadProject(file, home, false)
}

// environOf is the environment child processes start with.
func environOf(env *Env) []string {
	if env.Environ == nil {
		return os.Environ()
	}
	return env.Environ()
}

// projectOptional is whether Composer's tryComposer would go on without a project after err, as it does
// when composer.json is missing or fails the schema.
func projectOptional(c *Context, err error) bool {
	if errors.As(err, new(*jsonfile.ValidationError)) {
		return true
	}
	file, fileErr := composerconfig.ComposerFile(composerconfig.Env(c.Env.Getenv))
	return fileErr == nil && !fsutil.Exists(file)
}

func configValue(p *project.Project, key string) any {
	value, _ := p.Config.Get(key, 0)
	return value
}

// shownManifest is the manifest a message names: pico.yaml in a pico.yaml project, since Pico carries the
// composer.json change into it, else file.
func shownManifest(env *Env, file string) string {
	if yaml := yamlManifestOf(env, file); yaml != "" {
		return yaml
	}
	return file
}

// defaultRepos is RepositoryFactory::defaultReposWithDefaultManager: the configuration outside a project and
// the repositories it lists, Packagist unless disabled.
func defaultRepos(c *Context, command string) (*composerconfig.Config, []repository.Named, error) {
	config, err := c.createConfig(getwd(c.Env))
	if err != nil {
		return nil, nil, err
	}
	http, err := project.NewHTTP(config, c.IO, c.Env.Getenv, command)
	if err != nil {
		return nil, nil, err
	}
	named, err := repository.DefaultRepos(repository.NewManager(c.Ctx, transport.TerminalIO{IO: c.IO}, config, http, environOf(c.Env)))
	return config, named, err
}
