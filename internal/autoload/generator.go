// Package autoload ports Composer's AutoloadGenerator: it writes vendor/autoload.php and the
// vendor/composer files that map classes, namespaces and files to paths for the PHP runtime.
package autoload

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/classmap"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpruntime"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Writer receives the warnings a dump prints.
type Writer interface{ WriteError(message string) }

// warn shows n as a card when the writer draws them, and as Composer's line otherwise.
func (g *generator) warn(n ui.Notice) {
	if notifier, ok := g.io.(interface{ Notify(ui.Verbosity, ui.Notice) }); ok {
		notifier.Notify(ui.Normal, n)
		return
	}
	g.io.WriteError(n.Composer)
}

// Options are the settings and flags dump-autoload and installs pass to the generator.
type Options struct {
	// VendorDir is the vendor-dir setting, and Cwd the project directory.
	VendorDir, Cwd string
	// DevMode includes autoload-dev and dev packages; nil reads installed.json's "dev" flag.
	DevMode *bool
	// Optimize scans PSR-0 and PSR-4 folders into the class map.
	Optimize bool
	// ClassMapAuthoritative only loads classes from the class map, and implies Optimize.
	ClassMapAuthoritative bool
	// Apcu caches lookups in APCu under ApcuPrefix, or a random prefix when it is nil.
	Apcu       bool
	ApcuPrefix *string
	// UseIncludePath and PrependAutoloader are the use-include-path and prepend-autoloader settings.
	UseIncludePath, PrependAutoloader bool
	// Suffix names the autoloader classes. Empty falls back to ConfigSuffix (autoloader-suffix), the
	// suffix in the current vendor/autoload.php, LockHash, then a random one.
	Suffix       string
	ConfigSuffix *string
	LockHash     string
	// PlatformCheck is the platform-check setting: false, true or "php-only".
	PlatformCheck  any
	PlatformFilter platform.Filter
	// StrictAmbiguous warns about duplicate classes in test, fixture, example and stub folders too.
	StrictAmbiguous bool
	// DryRun scans and returns the class map without writing files.
	DryRun bool
	// Cache, when set, reuses classes found in files with the same contents.
	Cache *classmap.Cache
	// Scripts dispatches pre-autoload-dump and post-autoload-dump with the dump's dev mode; nil runs none.
	Scripts func(event string, devMode, optimize bool) error
}

type generator struct {
	io             Writer
	devMode        bool
	platformFilter platform.Filter
	cwd, realCwd   string
	basePath       string
	vendorPath     string
	// carried is the suffix of the autoload.php the dump replaces.
	carried        string
	targetDir      string
	vendorPathCode string
	appBaseDirCode string
	// facts records what the dump reads from the filesystem, and outputs the digest of each file it writes.
	facts    *classmap.Facts
	outputs  map[string][sha256.Size]byte
	contents map[[sha256.Size]byte]string
}

// Dump is AutoloadGenerator::dump with the "composer" target folder. It returns the class map it built.
func Dump(io Writer, local *repository.InstalledFilesystem, root packages.Interface, paths repository.InstallPaths, opts Options) (*classmap.ClassMap, error) {
	messages := &recorder{Writer: io}
	g := &generator{io: messages, platformFilter: opts.PlatformFilter, cwd: opts.Cwd, facts: opts.Cache.Facts(), outputs: map[string][sha256.Size]byte{},
		contents: map[[sha256.Size]byte]string{}}
	canonical, err := repository.CanonicalPackages(local)
	if err != nil {
		return nil, err
	}
	switch {
	case opts.DevMode != nil:
		g.devMode = *opts.DevMode
	case local.DevMode != nil:
		g.devMode = *local.DevMode
	}
	optimize := opts.Optimize || opts.ClassMapAuthoritative
	if opts.Scripts != nil {
		if err := opts.Scripts("pre-autoload-dump", g.devMode, optimize); err != nil {
			return nil, err
		}
	}
	dumped := func(classMap *classmap.ClassMap) (*classmap.ClassMap, error) {
		if opts.Scripts != nil {
			if err := opts.Scripts("post-autoload-dump", g.devMode, optimize); err != nil {
				return nil, err
			}
		}
		return classMap, nil
	}

	vendorPathToTargetDirCode, err := g.setPaths(opts)
	if err != nil {
		return nil, err
	}

	packageMap, err := buildPackageMap(root, canonical, paths)
	if err != nil {
		return nil, err
	}
	devNames := local.DevPackageNames
	g.carried = g.carriedSuffix()
	key, err := memoKey(opts, packageMap, devNames, g.devMode, local.Content(), g.keySuffix(opts))
	if err != nil {
		return nil, err
	}
	if result, ok := opts.Cache.Reuse(key); ok {
		// Saves the facts Reuse had to check by content with their new states, so the next run only stats them.
		if err := opts.Cache.Save(); err != nil {
			return nil, err
		}
		return dumped(replay(io, result))
	}
	parsed := g.parseAutoloads(packageMap, !g.devMode, devNames)

	namespacesFile := g.namespaceFile("autoload_namespaces.php", parsed.psr0)
	psr4File := g.namespaceFile("autoload_psr4.php", parsed.psr4)

	dirLoader := g.rootDirLoader(root)

	classMap, err := g.scan(opts, parsed, optimize)
	if err != nil {
		return nil, err
	}
	classes := classMap.Classes()
	classPaths := map[string]string{}
	for _, class := range classes {
		classPaths[class], _ = classMap.Path(class)
	}
	suffix := g.suffix(opts)
	includeFiles := g.filesFile(parsed.files)
	// The static file repeats the class map, so both are built at once.
	type built struct {
		code string
		err  error
	}
	static := make(chan built, 1)
	go func() {
		maps, err := g.staticMaps(parsed, classes, classPaths, includeFiles != "")
		if err != nil {
			static <- built{err: err}
			return
		}
		static <- built{code: g.staticFile(suffix, maps)}
	}()
	classmapFile := g.classmapFile(classes, classPaths)

	if opts.DryRun {
		return classMap, nil
	}

	files := map[string]string{
		"autoload_namespaces.php": namespacesFile,
		"autoload_psr4.php":       psr4File,
		"autoload_classmap.php":   classmapFile,
	}
	for _, name := range []string{"autoload_namespaces.php", "autoload_psr4.php", "autoload_classmap.php"} {
		if err := g.put(g.targetDir+"/"+name, files[name]); err != nil {
			return nil, err
		}
	}
	includePaths := g.includePathsFile(packageMap)
	if err := g.putOrRemove(g.targetDir+"/include_paths.php", includePaths); err != nil {
		return nil, err
	}
	if err := g.putOrRemove(g.targetDir+"/autoload_files.php", includeFiles); err != nil {
		return nil, err
	}
	staticFile := <-static
	if staticFile.err != nil {
		return nil, staticFile.err
	}
	if err := g.put(g.targetDir+"/autoload_static.php", staticFile.code); err != nil {
		return nil, err
	}

	checkPlatform := opts.PlatformCheck != false && !opts.PlatformFilter.IgnoresAll()
	platformCheck := ""
	if checkPlatform {
		platformCheck = g.platformCheck(packageMap, opts.PlatformCheck == true, devNames)
		checkPlatform = platformCheck != ""
	}
	if err := g.putOrRemove(g.targetDir+"/platform_check.php", platformCheck); err != nil {
		return nil, err
	}

	prepend := "true"
	if !opts.PrependAutoloader {
		prepend = "false"
	}
	real := realFile{suffix: suffix, prepend: prepend, targetDirLoader: dirLoader, includePaths: includePaths != "",
		includeFiles: includeFiles != "", globalIncludePath: opts.UseIncludePath, platformCheck: checkPlatform,
		authoritative: opts.ClassMapAuthoritative, apcu: opts.Apcu}
	if opts.Apcu {
		real.apcuPrefix = apcuPrefix(opts.ApcuPrefix)
	}
	if err := g.writeLoader(vendorPathToTargetDirCode, real); err != nil {
		return nil, err
	}
	if opts.Cache != nil {
		opts.Cache.Remember(&classmap.Result{Key: key, Outputs: g.outputs, Contents: g.contents, Messages: messages.messages, Violations: classMap.PsrViolations(),
			Classes: classMap.Count(), Ambiguous: opts.StrictAmbiguous && classMap.HasAmbiguities(false)})
		if err := opts.Cache.Save(); err != nil {
			return nil, err
		}
	}
	return dumped(classMap)
}

// setPaths creates vendor/composer and sets the dump's real paths and the PHP code that names them. It
// returns the code that names the target folder from the vendor folder.
func (g *generator) setPaths(opts Options) (vendorPathToTargetDirCode string, err error) {
	if err := os.MkdirAll(opts.VendorDir, 0o777); err != nil { // #nosec G301 -- the umask applies.
		return "", err
	}
	if g.realCwd, err = g.realpath(opts.Cwd); err != nil {
		return "", err
	}
	g.basePath = fsutil.NormalizePath(g.realCwd)
	vendorReal, err := g.realpath(opts.VendorDir)
	if err != nil {
		return "", err
	}
	g.vendorPath = fsutil.NormalizePath(vendorReal)
	g.targetDir = g.vendorPath + "/composer"
	if err := os.MkdirAll(g.targetDir, 0o777); err != nil { // #nosec G301 -- the umask applies.
		return "", err
	}
	realTarget, err := g.realpath(g.targetDir)
	if err != nil {
		return "", err
	}
	g.vendorPathCode = fsutil.FindShortestPathCode(realTarget, g.vendorPath, true, false, false)
	vendorPathToTargetDirCode = fsutil.FindShortestPathCode(g.vendorPath, realTarget, true, false, false)
	g.appBaseDirCode = strings.ReplaceAll(fsutil.FindShortestPathCode(g.vendorPath, g.basePath, true, false, false), "__DIR__", "$vendorDir")
	return vendorPathToTargetDirCode, nil
}

// rootDirLoader is the loader a root package with target-dir and PSR-0 prefixes needs, or "".
func (g *generator) rootDirLoader(root packages.Interface) string {
	mainAutoload, _ := root.Data().Autoload.(*phpjson.Array)
	if target := root.Data().CleanTargetDir(); target != nil && phpjson.Truthy(*target) {
		if psr0, ok := phpjson.Path(mainAutoload, "psr-0").(*phpjson.Array); ok && psr0.Len() > 0 {
			levels := strings.Count(fsutil.NormalizePath(*target), "/") + 1
			var prefixes []string
			for _, key := range psr0.Keys() {
				prefixes = append(prefixes, exportKey(key))
			}
			return targetDirLoader(fsutil.FindShortestPathCode(g.targetDir, g.basePath, true, false, false), prefixes, levels)
		}
	}
	return ""
}

// scan builds the class map: the classmap folders, with optimize the PSR folders too, plus Composer's
// InstalledVersions, after warning about ambiguous classes and PSR violations.
func (g *generator) scan(opts Options, parsed autoloads, optimize bool) (*classmap.ClassMap, error) {
	scanner := classmap.NewGenerator([]string{"php", "inc", "hh"}, opts.Cwd)
	scanner.Cache = opts.Cache
	prefetch := slices.Clone(parsed.classmap)
	if optimize {
		prefetch = append(prefetch, g.psrDirs(parsed)...)
	}
	scanner.Prefetch(prefetch)
	for _, dir := range parsed.classmap {
		if err := scanner.ScanPaths(dir, g.exclusionRegex(dir, parsed.exclude), classmap.TypeClassmap, ""); err != nil {
			return nil, err
		}
	}
	if optimize {
		if err := g.scanPsr(scanner, parsed); err != nil {
			return nil, err
		}
	}
	classMap := scanner.Map
	classMap.AddClass(`Composer\InstalledVersions`, g.vendorPath+"/composer/InstalledVersions.php")
	g.warnAmbiguous(classMap, !opts.StrictAmbiguous)
	classMap.ClearPsrViolationsByPath(g.vendorPath)
	for _, violation := range classMap.PsrViolations() {
		g.warn(ui.Warning("<warning>"+violation+"</warning>", "Class skipped by autoload", ui.Escape(violation)))
	}
	classMap.Sort()
	return classMap, nil
}

// writeLoader writes vendor/autoload.php, autoload_real.php and Composer's ClassLoader with its license.
func (g *generator) writeLoader(vendorPathToTargetDirCode string, real realFile) error {
	if err := g.put(g.vendorPath+"/autoload.php", autoloadFile(vendorPathToTargetDirCode, real.suffix)); err != nil {
		return err
	}
	if err := g.put(g.targetDir+"/autoload_real.php", autoloadRealFile(real)); err != nil {
		return err
	}
	if err := g.put(g.targetDir+"/ClassLoader.php", string(phpruntime.ClassLoader)); err != nil {
		return err
	}
	if err := g.put(g.targetDir+"/LICENSE", string(phpruntime.License)); err != nil {
		return err
	}
	return nil
}

// buildPackageMap pairs the root package and each installed package with its install path.
func buildPackageMap(root packages.Interface, canonical []packages.Interface, paths repository.InstallPaths) ([]entry, error) {
	packageMap := []entry{{pkg: root, hasPath: true, root: true}}
	for _, pkg := range canonical {
		if _, alias := pkg.(*packages.Alias); alias {
			continue
		}
		if err := validatePackage(pkg); err != nil {
			return nil, err
		}
		path, err := paths.InstallPath(pkg)
		if err != nil {
			return nil, err
		}
		packageMap = append(packageMap, entry{pkg: pkg, path: path, hasPath: path != ""})
	}
	return packageMap, nil
}

// psrDirs lists the PSR-4 and PSR-0 folders scanPsr scans.
func (g *generator) psrDirs(parsed autoloads) []string {
	var dirs []string
	for _, maps := range []*phpjson.Array{parsed.psr4, parsed.psr0} {
		for _, key := range maps.Keys() {
			value, _ := maps.Get(key)
			for _, dir := range stringList(value) {
				dirs = append(dirs, g.absolute(dir))
			}
		}
	}
	return dirs
}

// scanPsr adds the classes under the PSR-4 and PSR-0 folders, longest namespace first.
func (g *generator) scanPsr(scanner *classmap.Generator, parsed autoloads) error {
	type group struct {
		paths []string
		kind  string
	}
	groups := phpjson.NewArray()
	for _, kind := range []struct {
		name string
		maps *phpjson.Array
	}{{classmap.TypePsr4, parsed.psr4}, {classmap.TypePsr0, parsed.psr0}} {
		for _, key := range kind.maps.Keys() {
			value, _ := kind.maps.Get(key)
			existing, _ := groups.Get(key)
			list, _ := existing.([]group)
			groups.Set(key, append(list, group{stringList(value), kind.name}))
		}
	}
	groups = krsort(groups)
	for _, key := range groups.Keys() {
		value, _ := groups.Get(key)
		for _, grp := range value.([]group) {
			for _, dir := range grp.paths {
				dir = g.absolute(dir)
				if !g.facts.IsDir(dir) {
					continue
				}
				if err := scanner.ScanPaths(dir, g.exclusionRegex(dir, parsed.exclude), grp.kind, key.String()); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (g *generator) warnAmbiguous(classMap *classmap.ClassMap, filter bool) {
	ambiguousClasses := classMap.AmbiguousClasses(filter)
	for _, ambiguous := range ambiguousClasses {
		path, _ := classMap.Path(ambiguous.Class)
		found := "found in both"
		if len(ambiguous.Paths) > 1 {
			found = fmt.Sprintf("found %dx: in", len(ambiguous.Paths)+1)
		}
		g.warn(ui.Warning(`<warning>Warning: Ambiguous class resolution, "`+ambiguous.Class+`" was `+found+` "`+path+`" and "`+
			strings.Join(ambiguous.Paths, `", "`)+`", the first will be used.</warning>`,
			ui.Escape(ambiguous.Class+" is defined more than once"),
			ui.Escape("Pico autoloads "+path+" and ignores "+strings.Join(ambiguous.Paths, ", ")+".")))
	}
	folders := classMap.AmbiguousFolders(filter)
	for _, paths := range folders {
		g.warn(ui.Warning(`<warning>Warning: Ambiguous path casing, "`+strings.Join(paths, `", "`)+`" only differ in casing`+
			` and merge into one on case-insensitive filesystems (e.g. Windows and macOS), which breaks autoloading there.</warning>`,
			"Folders differ only in casing", ui.Escape(strings.Join(paths, ", ")),
			"Windows and macOS see them as one folder, which breaks autoloading there."))
	}
	if len(ambiguousClasses) > 0 || len(folders) > 0 {
		g.io.WriteError("<info>To resolve ambiguity in classes not under your control you can ignore them by path using " +
			"<href=https://getcomposer.org/doc/04-schema.md#exclude-files-from-classmaps>exclude-from-classmap</>")
	}
}

var suffixInAutoload = lazyregexp.New(`ComposerAutoloaderInit([^:\s]+)::`)
var hexHash = lazyregexp.New(`^[a-f0-9]+$`)

// suffix picks the autoloader class suffix, keeping the current one when nothing sets it.
func (g *generator) suffix(opts Options) string {
	if opts.Suffix != "" {
		return opts.Suffix
	}
	if opts.ConfigSuffix != nil {
		return *opts.ConfigSuffix
	}
	if g.carried != "" {
		return g.carried
	}
	if hexHash.MatchString(opts.LockHash) {
		return opts.LockHash
	}
	return randomHex(16)
}

// keySuffix is the suffix the dump writes, for the memo key, or "" when it is random. A fresh vendor and
// the one it leaves behind both get the lock's hash, so they share a key.
func (g *generator) keySuffix(opts Options) string {
	if opts.ConfigSuffix == nil && g.carried == "" && !hexHash.MatchString(opts.LockHash) {
		return ""
	}
	return g.suffix(opts)
}

// carriedSuffix is the suffix of the autoload.php in vendor, or "" without one.
func (g *generator) carriedSuffix() string {
	content, err := os.ReadFile(g.vendorPath + "/autoload.php") // #nosec G304 -- the project's own autoloader.
	if err != nil {
		return ""
	}
	if m := suffixInAutoload.FindSubmatch(content); m != nil {
		return string(m[1])
	}
	return ""
}

func apcuPrefix(prefix *string) string {
	if prefix != nil {
		return phpjson.VarExport(*prefix, "")
	}
	return phpjson.VarExport(randomHex(10), "")
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// staticMaps lists the static properties autoload_static.php declares: the files map, then the
// ClassLoader properties the generated maps fill, as ClassLoader::set, setPsr4 and addClassMap store them.
func (g *generator) staticMaps(parsed autoloads, classes []string, classPaths map[string]string, withFiles bool) ([]staticMap, error) {
	evaluate := g.evaluate
	var maps []staticMap
	if withFiles {
		files := phpjson.NewArray()
		for _, key := range parsed.files.Keys() {
			value, _ := parsed.files.Get(key)
			files.Set(key, evaluate(value.(string)))
		}
		maps = append(maps, staticMap{"files", files})
	}
	lengths, dirs, fallback4 := phpjson.NewArray(), phpjson.NewArray(), phpjson.NewArray()
	for _, key := range parsed.psr4.Keys() {
		value, _ := parsed.psr4.Get(key)
		paths := evaluatedList(stringList(value), evaluate)
		prefix := key.String()
		if !phpjson.Truthy(prefix) {
			fallback4 = paths
			continue
		}
		if !strings.HasSuffix(prefix, `\`) {
			return nil, errors.New("A non-empty PSR-4 prefix must end with a namespace separator.")
		}
		group := subArray(lengths, prefix[:1])
		group.SetString(prefix, int64(len(prefix)))
		dirs.SetString(prefix, paths)
	}
	prefixes0, fallback0 := phpjson.NewArray(), phpjson.NewArray()
	for _, key := range parsed.psr0.Keys() {
		value, _ := parsed.psr0.Get(key)
		paths := evaluatedList(stringList(value), evaluate)
		prefix := key.String()
		if !phpjson.Truthy(prefix) {
			fallback0 = paths
			continue
		}
		subArray(prefixes0, prefix[:1]).SetString(prefix, paths)
	}
	classMap := phpjson.NewArray()
	for _, class := range classes {
		classMap.SetString(class, evaluate(classPaths[class]))
	}
	for _, m := range []staticMap{
		{"prefixLengthsPsr4", lengths}, {"prefixDirsPsr4", dirs}, {"fallbackDirsPsr4", fallback4},
		{"prefixesPsr0", prefixes0}, {"fallbackDirsPsr0", fallback0}, {"classMap", classMap},
	} {
		if m.value.Len() > 0 {
			maps = append(maps, m)
		}
	}
	return maps, nil
}

func subArray(parent *phpjson.Array, key string) *phpjson.Array {
	existing, ok := parent.GetString(key)
	if ok {
		return existing.(*phpjson.Array)
	}
	child := phpjson.NewArray()
	parent.SetString(key, child)
	return child
}

func evaluatedList(paths []string, evaluate func(string) string) *phpjson.Array {
	list := phpjson.NewArray()
	for _, path := range paths {
		list.Append(evaluate(path))
	}
	return list
}

// evaluate is the value PHP computes for pathCode(path) when the generated map is required: the path
// relative to $vendorDir or $baseDir, made absolute again.
func (g *generator) evaluate(path string) string {
	if !fsutil.IsAbsolutePath(path) {
		path = g.basePath + "/" + path
	}
	path = fsutil.NormalizePath(path)
	// code is the part pathCode exports, which decides the phar:// prefix as it does there.
	var code, value string
	if strings.HasPrefix(path+"/", g.vendorPath+"/") {
		code, value = path[len(g.vendorPath):], path
	} else if rel := fsutil.NormalizePath(fsutil.FindShortestPath(g.basePath, path, true, false)); !fsutil.IsAbsolutePath(rel) {
		code, value = "/"+rel, g.basePath+"/"+rel
	} else {
		code, value = rel, rel
	}
	if isPharPath(code) {
		return "phar://" + value
	}
	return value
}

func (g *generator) realpath(path string) (string, error) {
	resolved, ok := g.facts.Realpath(path)
	if !ok {
		return "", fmt.Errorf("realpath of %s failed", filepath.ToSlash(path))
	}
	return resolved, nil
}
