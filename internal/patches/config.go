package patches

import (
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

// The class names the disable-* settings list, as the plugin's capabilities name them.
const (
	rootResolver         = `\cweagans\Composer\Resolver\RootComposer`
	patchesFileResolver  = `\cweagans\Composer\Resolver\PatchesFile`
	dependenciesResolver = `\cweagans\Composer\Resolver\Dependencies`
	composerDownloader   = `\cweagans\Composer\Downloader\ComposerDownloader`
	gitPatcher           = `\cweagans\Composer\Patcher\GitPatcher`
	gitInitPatcher       = `\cweagans\Composer\Patcher\GitInitPatcher`
)

// Config is the plugin's extra.composer-patches configuration, read as ConfigurablePlugin::getConfig reads
// it: the default, then the extra value when set, then a COMPOSER_PATCHES_* environment variable.
type Config struct {
	DisableResolvers, DisableDownloaders, DisablePatchers []string
	DefaultPatchDepth                                     int64
	// PackageDepths is the depth for each package that sets one.
	PackageDepths           map[string]int64
	PatchesFile             string
	IgnoreDependencyPatches []string
}

// ReadConfig reads the configuration from the root package's extra.
func ReadConfig(extra *phpjson.Array, getenv func(string) (string, bool)) Config {
	settings, _ := phpjson.Path(extra, "composer-patches").(*phpjson.Array)
	value := func(key string) any {
		if settings == nil {
			return nil
		}
		v, _ := settings.GetString(key)
		return v
	}
	env := func(key string) (string, bool) {
		return getenv("COMPOSER_PATCHES_" + strings.ToUpper(strings.ReplaceAll(key, "-", "_")))
	}
	list := func(key string) []string {
		var out []string
		if v, ok := value(key).(*phpjson.Array); ok {
			for _, item := range v.Values() {
				out = append(out, phpjson.ToString(item))
			}
		}
		if raw, ok := env(key); ok {
			// castEnvvarToList: a comma-separated list, or the previous value when it names nothing.
			var items []string
			for _, item := range strings.Split(strings.TrimSpace(raw), ",") {
				if item != "" && item != "0" {
					items = append(items, item)
				}
			}
			if len(items) > 0 {
				out = items
			}
		}
		return out
	}

	c := Config{
		DisableResolvers:        list("disable-resolvers"),
		DisableDownloaders:      list("disable-downloaders"),
		DisablePatchers:         list("disable-patchers"),
		DefaultPatchDepth:       1,
		PackageDepths:           map[string]int64{},
		PatchesFile:             "patches.json",
		IgnoreDependencyPatches: list("ignore-dependency-patches"),
	}
	if v := value("default-patch-depth"); v != nil {
		c.DefaultPatchDepth = phpjson.ToInt(v)
	}
	if raw, ok := env("default-patch-depth"); ok {
		c.DefaultPatchDepth = phpjson.ToInt(raw)
	}
	if depths, ok := value("package-depths").(*phpjson.Array); ok {
		for _, key := range depths.Keys() {
			v, _ := depths.Get(key)
			c.PackageDepths[key.String()] = phpjson.ToInt(v)
		}
	}
	if v := value("patches-file"); v != nil {
		c.PatchesFile = phpjson.ToString(v)
	}
	if raw, ok := env("patches-file"); ok {
		c.PatchesFile = raw
	}
	return c
}

// depth is Patches::guessDepth: the patch's own depth, the package's, drupal/core's 2, or the default.
func (c Config) depth(p *Patch) int64 {
	if p.Depth != nil {
		return *p.Depth
	}
	if depth, ok := c.PackageDepths[p.Package]; ok {
		return depth
	}
	if p.Package == "drupal/core" {
		return 2
	}
	return c.DefaultPatchDepth
}

// LockPath is Patches::getPatchesLockFilePath: patches.lock.json beside composer.json, or
// <name>-patches.lock.json beside a manifest with another name.
func LockPath(composerFile string) string {
	dir := filepath.Dir(composerFile)
	base := strings.TrimSuffix(filepath.Base(composerFile), filepath.Ext(composerFile))
	if base == "composer" {
		return filepath.Join(dir, "patches.lock.json")
	}
	return filepath.Join(dir, base+"-patches.lock.json")
}
