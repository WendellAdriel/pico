package cli

import (
	"cmp"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/binary"
	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/policy"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/ui"
)

// suggester returns the values an argument or option suggests, as the closures of Composer's
// CompletionTrait do.
type suggester func(s *completer, in *completionInput) ([]string, error)

// commandSuggestions are the suggested values of each command's arguments, and of its options under
// "--name".
var commandSuggestions = map[string]map[string]suggester{
	"archive":             {"package": availablePackages(99), "--format": fixed("tar", "tar.gz", "tar.bz2", "zip")},
	"audit":               {"--format": auditFormats, "--abandoned": fixed("ignore", "report", "fail"), "--ignore-severity": fixed("low", "medium", "high", "critical")},
	"browse":              {"packages": installedPackages(true, false)},
	"bump":                {"packages": rootRequirements},
	"check-platform-reqs": {"--format": fixed("json", "text")},
	"config":              {"setting-key": settingKeys},
	"create-project":      {"package": availablePackages(99), "--prefer-install": preferInstall, "--audit-format": auditFormats},
	"depends":             {"package": installedPackages(true, true)},
	"exec":                {"binary": binaries},
	"fund":                {"--format": fixed("text", "json")},
	"init":                {"--require": availableInclPlatform, "--require-dev": availableInclPlatform},
	"install":             {"--prefer-install": preferInstall, "--audit-format": auditFormats},
	"licenses":            {"--format": fixed("text", "json", "summary")},
	"outdated":            {"package": installedPackages(false, false), "--format": fixed("json", "text"), "--ignore": installedPackages(false, false)},
	"patch":               {"package": installedPackages(false, false)},
	"policy":              {"action": fixed("add-source"), "name": policyListNames, "arg1": policySourceTypes},
	"prohibits":           {"package": availablePackages(99)},
	"reinstall":           {"packages": installedPackages(false, false), "--prefer-install": preferInstall, "--type": installedTypes(false)},
	"remove":              {"packages": rootRequirements, "--audit-format": auditFormats},
	"repository":          {"action": fixed("list", "add", "remove", "set-url", "get-url", "enable", "disable"), "name": repositoryNames, "arg1": repositoryTypes, "--before": repositoryNames, "--after": repositoryNames},
	"require":             {"packages": availableInclPlatform, "--prefer-install": preferInstall, "--audit-format": auditFormats},
	"run-script":          {"script": scriptNames},
	"search":              {"--format": fixed("json", "text")},
	"show":                {"package": packageBasedOnMode, "--ignore": installedPackages(false, false), "--format": fixed("json", "text")},
	"suggests":            {"packages": installedPackages(true, false)},
	"update":              {"packages": installedPackages(false, false), "--prefer-install": preferInstall, "--audit-format": auditFormats, "--bump-after-update": fixed("dev", "no-dev", "all")},
}

var (
	preferInstall = fixed("dist", "source", "auto")
	auditFormats  = fixed("table", "plain", "json", "summary")
	// platformPrefix is the start of a word that may name a platform package.
	platformPrefix = lazyregexp.New(`^(ext|lib|php)(-|$)|^com`)
)

func fixed(values ...string) suggester {
	return func(*completer, *completionInput) ([]string, error) { return values, nil }
}

// completeCommand is the command's complete method: Symfony's own commands, global's, or the suggested
// values of the argument or option under the cursor.
func (s *completer) completeCommand(command *Command, in *completionInput) ([]string, error) {
	switch command.Name {
	case "help":
		if in.mustSuggestArgument("command_name") {
			commands, _, err := describer{app: s.c.App}.applicationDescription("", false)
			names := make([]string, len(commands))
			for i, command := range commands {
				names[i] = command.Name
			}
			return names, err
		}
		if in.mustSuggestOption("format") {
			return descriptorFormats, nil
		}
		return nil, nil
	case "list":
		if in.mustSuggestArgument("namespace") {
			_, namespaces, err := describer{app: s.c.App}.applicationDescription("", false)
			ids := make([]string, len(namespaces))
			for i, namespace := range namespaces {
				ids[i] = namespace.id
			}
			return ids, err
		}
		if in.mustSuggestOption("format") {
			return descriptorFormats, nil
		}
		return nil, nil
	case "completion":
		if in.mustSuggestArgument("shell") {
			return completionShells, nil
		}
		return nil, nil
	case "global":
		return s.completeGlobal(in)
	}
	key := in.name
	switch in.kind {
	case completeOptionValue:
		key = "--" + in.name
	case completeArgumentValue:
	default:
		return nil, nil
	}
	suggest, ok := commandSuggestions[command.Name][key]
	if !ok {
		return nil, nil
	}
	return suggest(s, in)
}

// descriptorFormats are DescriptorHelper's formats.
var descriptorFormats = []string{"txt", "xml", "json", "md"}

// completeGlobal is GlobalCommand::complete: command names, or the values of the command that global
// runs, completed in COMPOSER_HOME.
func (s *completer) completeGlobal(in *completionInput) ([]string, error) {
	registry := s.c.App.registry
	if in.mustSuggestArgument("command-name") {
		var names []string
		for _, name := range registry.order {
			if command := registry.byName[name]; !command.Hidden {
				names = append(names, command.Name)
			}
		}
		return names, nil
	}
	name, _ := in.Argument("command-name").(string)
	command, ok := registry.byName[name]
	if !ok {
		return nil, nil
	}
	// The words without the "global" that GlobalCommand's input drops.
	words, current := slices.Clone(in.words), in.current
	if i := slices.IndexFunc(words[1:], globalWord.MatchString); i >= 0 {
		words = slices.Delete(words, i+1, i+2)
		if i+1 < current {
			current--
		}
	}
	var values []string
	if composer, set := s.c.Env.Getenv("COMPOSER"); set && composer != "" {
		_ = s.c.Env.Unsetenv("COMPOSER")
	}
	err := s.inHome(func() error {
		sub := newCompletionInput(words, current)
		if err := sub.bind(s.c.App.mergedDefinition(command)); err != nil {
			return err
		}
		s.p, s.home = nil, true
		var err error
		values, err = s.completeCommand(command, sub)
		return err
	})
	return values, err
}

// globalWord is the word GlobalCommand::prepareSubcommandInput removes: "global" or a start of it.
var globalWord = lazyregexp.New(`^g(?:l(?:o(?:b(?:a(?:l)?)?)?)?)?$`)

// project is requireComposer with a NullIO: the project, loaded once. A missing composer.json ends
// completion with its message and exit code 1, as Application::getComposer does.
func (s *completer) project() (*project.Project, error) {
	if s.p != nil {
		return s.p, nil
	}
	if s.c.project != nil && !s.home {
		s.p = s.c.project
		return s.p, nil
	}
	out := s.c.IO
	s.c.IO = &ui.IO{Out: io.Discard, Err: io.Discard, Verbosity: ui.Quiet, Wording: PicoWording}
	p, err := s.c.loadProject(s.command.Name, false, nil)
	s.c.IO = out
	if err == nil {
		s.p = p
		return p, nil
	}
	file, fileErr := composerconfig.ComposerFile(composerconfig.Env(s.c.Env.Getenv))
	if fileErr == nil && !fsutil.Exists(file) {
		out.Wording = PicoWording
		out.WriteError(ui.Escape(err.Error()))
		return nil, &ExitError{Code: 1}
	}
	return nil, err
}

// installedPackages is suggestInstalledPackage: the locked or installed packages, the root first with
// includeRoot. includePlatform adds platform hints for an empty word and platform matches for a typed one.
func installedPackages(includeRoot, includePlatform bool) suggester {
	return func(s *completer, in *completionInput) ([]string, error) {
		p, err := s.project()
		if err != nil {
			return nil, err
		}
		repos, err := installedRepositories(p, includeRoot)
		if err != nil {
			return nil, err
		}
		var hints []string
		if includePlatform {
			platformRepo, err := lockedOrConfiguredPlatform(p)
			if err != nil {
				return nil, err
			}
			if in.value == "" {
				if hints, err = platformHints(platformRepo); err != nil {
					return nil, err
				}
			} else {
				repos = append(repos, platformRepo)
			}
		}
		installed, err := repository.NewInstalled(repos...)
		if err != nil {
			return nil, err
		}
		pkgs, err := installed.Packages()
		if err != nil {
			return nil, err
		}
		names := make([]string, 0, len(pkgs)+len(hints))
		for _, pkg := range pkgs {
			names = append(names, pkg.Name())
		}
		return append(names, hints...), nil
	}
}

// installedRepositories are the root package when includeRoot is set, then the locked packages or,
// without a lock, the installed ones.
func installedRepositories(p *project.Project, includeRoot bool) ([]repository.Repository, error) {
	var repos []repository.Repository
	if includeRoot {
		root, err := repository.NewRootPackage(packages.Clone(p.Root))
		if err != nil {
			return nil, err
		}
		repos = append(repos, root)
	}
	if !p.IsLocked() {
		return append(repos, p.Local), nil
	}
	locked, err := p.LockedRepository(true)
	if err != nil {
		return nil, err
	}
	return append(repos, locked), nil
}

// lockedOrConfiguredPlatform is the platform with the lock's overrides, or config.platform's without a
// lock.
func lockedOrConfiguredPlatform(p *project.Project) (*repository.Platform, error) {
	if p.IsLocked() {
		return p.LockedPlatformRepository()
	}
	platformRepo, _, err := p.PlatformRepository()
	return platformRepo, err
}

// platformHints are the platform names an empty word suggests: every php and composer package, the
// first extension and library, and the second cut short with "...".
func platformHints(platformRepo *repository.Platform) ([]string, error) {
	pkgs, err := platformRepo.Packages()
	if err != nil {
		return nil, err
	}
	type hint struct {
		prefix string
		count  int
	}
	hints := []hint{{"ext-", 0}, {"lib-", 0}, {"php", 99}, {"composer", 99}}
	var out []string
	for _, pkg := range pkgs {
		name := pkg.Name()
		i := slices.IndexFunc(hints, func(h hint) bool { return strings.HasPrefix(name, h.prefix) })
		if i < 0 {
			continue
		}
		switch h := &hints[i]; {
		case h.count == 0 || h.count >= 99:
			out = append(out, name)
			h.count++
		case h.count == 1:
			out = append(out, name[:min(len(name), max(len(name)-3, len(h.prefix)+1))]+"...")
			hints = slices.Delete(hints, i, i+1)
		}
	}
	return out, nil
}

// rootRequirements is suggestRootRequirement: the root's require names, then its require-dev names.
func rootRequirements(s *completer, _ *completionInput) ([]string, error) {
	p, err := s.project()
	if err != nil {
		return nil, err
	}
	var names []string
	for _, kind := range []string{packages.Require, packages.DevRequire} {
		for _, link := range p.Root.Links(kind) {
			names = append(names, link.Target)
		}
	}
	return names, nil
}

// installedTypes is suggestInstalledPackageTypes: each package type once, in package order.
func installedTypes(includeRoot bool) suggester {
	return func(s *completer, _ *completionInput) ([]string, error) {
		p, err := s.project()
		if err != nil {
			return nil, err
		}
		repos, err := installedRepositories(p, includeRoot)
		if err != nil {
			return nil, err
		}
		installed, err := repository.NewInstalled(repos...)
		if err != nil {
			return nil, err
		}
		pkgs, err := installed.Packages()
		if err != nil {
			return nil, err
		}
		var types []string
		for _, pkg := range pkgs {
			if kind := pkg.Data().PackageType(); !slices.Contains(types, kind) {
				types = append(types, kind)
			}
		}
		return types, nil
	}
}

// availablePackages is suggestAvailablePackage: vendors matching the word, shortest first, or package
// names once the word holds a slash or matches one vendor at most. limit caps the list.
func availablePackages(limit int) suggester {
	return func(s *completer, in *completionInput) ([]string, error) {
		if limit < 1 {
			return nil, nil
		}
		p, err := s.project()
		if err != nil {
			return nil, err
		}
		repos := repository.NewComposite(p.Repos.Repositories()...)
		query := "^" + lazyregexp.PregQuote(in.value)
		var results []repository.SearchResult
		vendors := false
		if !strings.Contains(in.value, "/") {
			if results, err = repos.Search(query, repository.SearchVendor, nil); err != nil {
				return nil, err
			}
			vendors = true
		}
		if len(results) <= 1 {
			if results, err = repos.Search(query, repository.SearchName, nil); err != nil {
				return nil, err
			}
			vendors = false
		}
		names := make([]string, len(results))
		for i, result := range results {
			names[i] = result.Name
		}
		if !vendors {
			return names[:min(limit, len(names))], nil
		}
		for i := range names {
			names[i] += "/"
		}
		slices.SortStableFunc(names, func(a, b string) int {
			if len(a) == len(b) {
				return strings.Compare(a, b)
			}
			return cmp.Compare(len(a), len(b))
		})
		var pinned []string
		if exact := slices.Index(names, in.value+"/"); exact >= 0 {
			pinned = append(pinned, names[exact])
			names = slices.Delete(names, exact, exact+1)
		}
		return append(pinned, names[:min(limit-len(pinned), len(names))]...), nil
	}
}

// availableInclPlatform is suggestAvailablePackageInclPlatform: platform names for a word that may start
// one, then available packages up to 99 names in all.
func availableInclPlatform(s *completer, in *completionInput) ([]string, error) {
	var matches []string
	if platformPrefix.MatchString(in.value) {
		var err error
		if matches, err = platformPackages(s, in); err != nil {
			return nil, err
		}
	}
	available, err := availablePackages(99-len(matches))(s, in)
	return append(matches, available...), err
}

// platformPackages is suggestPlatformPackage: the platform names, after config.platform, that start with
// the word.
func platformPackages(s *completer, in *completionInput) ([]string, error) {
	p, err := s.project()
	if err != nil {
		return nil, err
	}
	platformRepo, _, err := p.PlatformRepository()
	if err != nil {
		return nil, err
	}
	pkgs, err := platformRepo.Packages()
	if err != nil {
		return nil, err
	}
	pattern := packages.NameToRegexp(in.value + "*")
	var names []string
	for _, pkg := range pkgs {
		if pattern.MatchString(pkg.Name()) {
			names = append(names, pkg.Name())
		}
	}
	return names, nil
}

// packageBasedOnMode is ShowCommand's suggestion: available packages with --available or --all, platform
// packages with --platform, installed ones otherwise.
func packageBasedOnMode(s *completer, in *completionInput) ([]string, error) {
	switch {
	case phpTruthy(in.Option("available")) || phpTruthy(in.Option("all")):
		return availableInclPlatform(s, in)
	case phpTruthy(in.Option("platform")):
		return platformPackages(s, in)
	}
	return installedPackages(false, false)(s, in)
}

// scriptNames are the root's script names, for run-script.
func scriptNames(s *completer, _ *completionInput) ([]string, error) {
	p, err := s.project()
	if err != nil {
		return nil, err
	}
	scripts := p.Root.Data().Scripts
	if scripts == nil {
		return nil, nil
	}
	var names []string
	for _, key := range scripts.Keys() {
		names = append(names, key.String())
	}
	return names, nil
}

// binaries is ExecCommand::getBinaries: the files in bin-dir, then the root's own binaries, without the
// .bat copy that follows a binary.
func binaries(s *completer, _ *completionInput) ([]string, error) {
	p, err := s.project()
	if err != nil {
		return nil, err
	}
	binDir, err := p.Config.Get("bin-dir", 0)
	if err != nil {
		return nil, err
	}
	found, _ := filepath.Glob(filepath.Join(globEscape(phpjson.ToString(binDir)), "*"))
	slices.Sort(found)
	var names []string
	previous := ""
	for _, bin := range append(found, binary.Binaries(p.Root)...) {
		if previous != "" && bin == previous+".bat" {
			continue
		}
		previous = bin
		names = append(names, filepath.Base(bin))
	}
	return names, nil
}

func globEscape(path string) string {
	return strings.NewReplacer(`*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(path)
}

// configurablePackageProperties are ConfigCommand::CONFIGURABLE_PACKAGE_PROPERTIES.
var configurablePackageProperties = []string{"name", "type", "description", "homepage", "version", "minimum-stability", "prefer-stable", "keywords", "license", "repositories", "suggest", "extra"}

// settingKeys is ConfigCommand::suggestSettingKeys: the keys of the settings and repositories, with
// --unset only those the edited file sets, and the package properties, that start with the word.
func settingKeys(s *completer, in *completionInput) ([]string, error) {
	if phpTruthy(in.Option("list")) || phpTruthy(in.Option("editor")) || phpTruthy(in.Option("auth")) {
		return nil, nil
	}
	config, err := s.c.createConfig(getwd(s.c.Env))
	if err != nil {
		return nil, err
	}
	configPath, err := s.configFile(in, config)
	if err != nil {
		return nil, err
	}
	configFile := jsonfile.New(configPath)
	var data *phpjson.Array
	if configFile.Exists() {
		read, err := configFile.Read()
		if err != nil {
			return nil, err
		}
		data, _ = read.(*phpjson.Array)
		if err := config.Merge(read, configFile.Path); err != nil {
			return nil, err
		}
	}
	authPath := filepath.Join(filepath.Dir(configPath), "auth.json")
	if phpTruthy(in.Option("global")) {
		authPath, err = homeFile(config, "auth.json")
		if err != nil {
			return nil, err
		}
	}
	authFile := jsonfile.New(authPath)
	if authFile.Exists() {
		read, err := authFile.Read()
		if err != nil {
			return nil, err
		}
		wrapped := phpjson.NewArray()
		wrapped.SetString("config", read)
		if err := config.Merge(wrapped, authFile.Path); err != nil {
			return nil, err
		}
	}

	raw := config.Raw()
	settings, _ := raw.GetString("config")
	repositories, _ := raw.GetString("repositories")
	keys := append(flattenSettingKeys(settings, ""), flattenSettingKeys(repositories, "repositories.")...)
	if phpTruthy(in.Option("unset")) {
		sources := []string{configFile.Path, authFile.Path}
		var kept []string
		for _, key := range keys {
			source, err := config.SourceOf(key)
			if err != nil {
				return nil, err
			}
			if slices.Contains(sources, source) {
				kept = append(kept, key)
			}
		}
		keys = kept
	} else {
		keys = append(keys, configurablePackageProperties...)
	}
	if data != nil {
		properties := phpjson.NewArray()
		for _, key := range data.Keys() {
			if slices.Contains(configurablePackageProperties, key.String()) {
				value, _ := data.Get(key)
				properties.Set(key, value)
			}
		}
		keys = append(keys, flattenSettingKeys(properties, "")...)
	}
	if in.value != "" {
		keys = slices.DeleteFunc(keys, func(key string) bool { return !strings.HasPrefix(key, in.value) })
	}
	slices.Sort(keys)
	return slices.Compact(keys), nil
}

// flattenSettingKeys lists each key with its prefix, and the keys under maps that are not lists or
// repositories.
func flattenSettingKeys(value any, prefix string) []string {
	settings, ok := value.(*phpjson.Array)
	if !ok {
		return nil
	}
	var keys []string
	for _, key := range settings.Keys() {
		keys = append(keys, prefix+key.String())
		child, _ := settings.Get(key)
		if nested, ok := child.(*phpjson.Array); ok && !nested.IsList() && prefix != "repositories." {
			keys = append(keys, flattenSettingKeys(nested, prefix+key.String()+".")...)
		}
	}
	return keys
}

// configFile is BaseConfigCommand::getComposerConfigFile: config.json in COMPOSER_HOME with --global,
// otherwise --file or the project's composer.json.
func (s *completer) configFile(in *completionInput, config *composerconfig.Config) (string, error) {
	if phpTruthy(in.Option("global")) {
		return homeFile(config, "config.json")
	}
	if file, ok := in.Option("file").(string); ok {
		return file, nil
	}
	return composerconfig.ComposerFile(composerconfig.Env(s.c.Env.Getenv))
}

func homeFile(config *composerconfig.Config, name string) (string, error) {
	home, err := config.Get("home", 0)
	if err != nil {
		return "", err
	}
	return phpjson.ToString(home) + "/" + name, nil
}

// readConfigFile reads the file the config, repository or policy command edits.
func (s *completer) readConfigFile(in *completionInput) (*phpjson.Array, bool, error) {
	config, err := s.c.createConfig(getwd(s.c.Env))
	if err != nil {
		return nil, false, err
	}
	path, err := s.configFile(in, config)
	if err != nil {
		return nil, false, err
	}
	file := jsonfile.New(path)
	if !file.Exists() {
		return nil, false, nil
	}
	read, err := file.Read()
	if err != nil {
		return nil, false, err
	}
	data, _ := read.(*phpjson.Array)
	return data, true, nil
}

// repositoryTypes are the types repository add takes.
func repositoryTypes(_ *completer, in *completionInput) ([]string, error) {
	if in.Argument("action") == "add" {
		return []string{"composer", "vcs", "artifact", "path"}, nil
	}
	return nil, nil
}

// repositoryNames is RepositoryCommand::suggestRepoNames: packagist.org to enable or disable, or the
// named repositories of the edited file to remove or change.
func repositoryNames(s *completer, in *completionInput) ([]string, error) {
	action, _ := in.Argument("action").(string)
	if action == "enable" || action == "disable" {
		return []string{"packagist.org"}, nil
	}
	if !slices.Contains([]string{"remove", "set-url", "get-url"}, action) {
		return nil, nil
	}
	data, exists, err := s.readConfigFile(in)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, errors.New("composer.json does not exist")
	}
	var names []string
	if data != nil {
		repos, _ := data.GetString("repositories")
		if list, ok := repos.(*phpjson.Array); ok {
			for _, repo := range list.Values() {
				if entry, ok := repo.(*phpjson.Array); ok {
					if name, ok := entry.GetString("name"); ok && name != nil {
						names = append(names, phpjson.ToString(name))
					}
				}
			}
		}
	}
	slices.Sort(names)
	return names, nil
}

// policyListNames is PolicyCommand::suggestListNames: the custom policy lists the edited file defines.
func policyListNames(s *completer, in *completionInput) ([]string, error) {
	if in.Argument("action") != "add-source" {
		return nil, nil
	}
	data, exists, err := s.readConfigFile(in)
	if err != nil || !exists || data == nil {
		return nil, err
	}
	config, _ := data.GetString("config")
	settings, ok := config.(*phpjson.Array)
	if !ok {
		return nil, nil
	}
	lists, _ := settings.GetString("policy")
	policies, ok := lists.(*phpjson.Array)
	if !ok {
		return nil, nil
	}
	builtIn := []string{policy.Advisories, policy.Abandoned, policy.Malware, policy.Cooldown, "ignore-unreachable"}
	var names []string
	for _, key := range policies.Keys() {
		if !slices.Contains(builtIn, key.String()) {
			names = append(names, key.String())
		}
	}
	slices.Sort(names)
	return names, nil
}

// policySourceTypes are the source types policy add-source takes.
func policySourceTypes(_ *completer, in *completionInput) ([]string, error) {
	if in.Argument("action") == "add-source" {
		return []string{"url"}, nil
	}
	return nil, nil
}
