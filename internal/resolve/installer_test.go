package resolve

import (
	"bytes"
	"context"
	"crypto/md5" // #nosec G501 -- the lock "hash" Composer's fixtures expect.
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/testphp"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

const installerFixtures = "tests/Composer/Test/Fixtures/installer"

// unsupportedInstallerFixtures need the security advisory, filter list or cooldown policies of Phase 11.
var unsupportedInstallerFixtures = map[string]string{
	"install-policy-custom-list-block-scope-install.test":                         reasonFilter,
	"install-policy-malware-block-direct-dependency.test":                         reasonFilter,
	"install-policy-malware-block-scope-install.test":                             reasonFilter,
	"install-policy-malware-block-transitive-dependency.test":                     reasonFilter,
	"partial-update-policy-malware-block-locked-package.test":                     reasonFilter,
	"partial-update-security-advisory-matching-locked-dep-with-dependencies.test": reasonAdvisories,
	"update-abandoned-package-required-but-blocked-via-audit-config.test":         reasonAbandoned,
	"update-filter-entry-not-matching-only-exclude.test":                          reasonFilter,
	"update-mirrors-policy-malware-block-locked-package.test":                     reasonFilter,
	"update-mirrors-policy-malware-block-scope-install-locked-package.test":       reasonFilter,
	"update-policy-advisory-hidden-by-conflict.test":                              reasonAdvisories,
	"update-policy-advisory-matching-direct-dependency.test":                      reasonAdvisories,
	"update-policy-advisory-matching-indirect-dependency.test":                    reasonAdvisories,
	"update-policy-cooldown-advisory-blocked-older-versions.test":                 reasonCooldown,
	"update-policy-cooldown-composer-repo-without-published-time.test":            reasonCooldown,
	"update-policy-cooldown-problem-output.test":                                  reasonCooldown,
	"update-policy-cooldown-time-fallback.test":                                   reasonCooldown,
	"update-policy-cooldown-withholds-new-version.test":                           reasonCooldown,
	"update-policy-filter-entry-list-ignore-not-on-block.test":                    reasonFilter,
	"update-policy-filter-entry-matching-direct-dependency.test":                  reasonFilter,
	"update-policy-filter-entry-multiple-lists.test":                              reasonFilter,
	"update-policy-hidden-by-conflict-ignores-replacers.test":                     reasonAdvisories,
	"update-policy-hidden-by-conflict-transitive.test":                            reasonCooldown,
	"update-policy-malware-entry-ignore-source-not-matching.test":                 reasonFilter,
	"update-policy-malware-entry-matching-direct-dependency.test":                 reasonFilter,
	"update-security-advisory-branch-alias-matching.test":                         reasonAdvisories,
	"update-security-advisory-matching-direct-dependency-non-packagist.test":      reasonAdvisories,
	"update-security-advisory-matching-direct-dependency.test":                    reasonAdvisories,
	"update-security-advisory-matching-indirect-dependency.test":                  reasonAdvisories,
	"update-security-advisory-partial-advisory-blocking-direct-dependency.test":   reasonAdvisories,
}

const (
	reasonAdvisories = "needs the security advisory pool filter (Phase 11)"
	reasonFilter     = "needs the filter list pool filter (Phase 11)"
	reasonCooldown   = "needs the cooldown pool filter (Phase 11)"
	reasonAbandoned  = "needs the audit block-abandoned pool filter (Phase 11)"
)

var installerSections = map[string]bool{
	"TEST": true, "CONDITION": false, "COMPOSER": true, "LOCK": false, "INSTALLED": false, "RUN": true,
	"EXPECT-LOCK": false, "EXPECT-INSTALLED": false, "EXPECT-OUTPUT": false, "EXPECT-OUTPUT-OPTIMIZED": false,
	"EXPECT-EXIT-CODE": false, "EXPECT-EXCEPTION": false, "EXPECT": true,
}

func TestInstallerFixtures(t *testing.T) {
	fixtures := loadFixtures(t, installerFixtures, installerSections)
	slow := loadFixtures(t, installerFixtures+"-slow", installerSections)
	facts := fixturePlatformFacts(t)
	tree := t.TempDir()
	writeTree(t, filepath.Join(tree, "Fixtures", "installer"), testphp.SourceFiles(t, installerFixtures))
	writeTree(t, filepath.Join(tree, "Fixtures", "functional", "installed-versions"), testphp.SourceFiles(t, "tests/Composer/Test/Fixtures/functional/installed-versions"))
	writeTree(t, filepath.Join(tree, "DependencyResolver", "Fixtures", "poolbuilder"), testphp.SourceFiles(t, dependencyResolverFixtures+"/poolbuilder"))
	t.Chdir(tree)
	t.Setenv("COMPOSER_TESTS_ARE_RUNNING", "1")
	t.Setenv("COMPOSER_ROOT_VERSION", "")
	t.Setenv("COMPOSER_FUND", "")

	for _, f := range fixtures {
		t.Run(f.name, func(t *testing.T) {
			if reason, ok := unsupportedInstallerFixtures[f.name]; ok {
				t.Skip(reason)
			}
			t.Run("optimized", func(t *testing.T) { runInstallerFixture(t, tree, facts, f, true) })
			t.Run("raw", func(t *testing.T) { runInstallerFixture(t, tree, facts, f, false) })
		})
	}
	for _, f := range slow {
		t.Run("slow/"+f.name, func(t *testing.T) { runInstallerFixture(t, tree, facts, f, false) })
	}
}

// TestInstallerLocalFixtures runs Pico's own fixtures for behavior no upstream fixture covers.
// Each expectation was checked against the pinned Composer.
func TestInstallerLocalFixtures(t *testing.T) {
	facts := fixturePlatformFacts(t)
	paths, err := filepath.Glob(filepath.Join("testdata", "installer", "*.test"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no local fixtures: %v", err)
	}
	tree := t.TempDir()
	for _, path := range paths {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parseFixture(filepath.Base(path), content, installerSections)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(f.name, func(t *testing.T) {
			t.Setenv("COMPOSER_TESTS_ARE_RUNNING", "1")
			runInstallerFixture(t, tree, facts, f, true)
		})
	}
}

func writeTree(t *testing.T, dir string, files map[string][]byte) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func runInstallerFixture(t *testing.T, tree string, facts *platform.Facts, f fixture, optimize bool) {
	if optimize {
		t.Setenv("COMPOSER_POOL_OPTIMIZER", "1")
	} else {
		t.Setenv("COMPOSER_POOL_OPTIMIZER", "0")
	}
	switch strings.TrimSpace(f.sections["CONDITION"]) {
	case "":
	case "!defined('HHVM_VERSION')":
	case "putenv('COMPOSER_FUND=0')":
		t.Setenv("COMPOSER_FUND", "0")
	case "putenv('COMPOSER_FUND=1')":
		t.Setenv("COMPOSER_FUND", "1")
	default:
		t.Fatalf("unknown CONDITION %q", f.sections["CONDITION"])
	}

	composer := decodeSection(t, f, "COMPOSER").(*phpjson.Array)
	if repos, ok := get(composer, "repositories").(*phpjson.Array); ok {
		for _, raw := range repos.Values() {
			repo, _ := raw.(*phpjson.Array)
			url, isString := get(repo, "url").(string)
			if get(repo, "type") == "composer" && isString && regexp.MustCompile(`^file://[^/]`).MatchString(url) {
				repo.SetString("url", "file://"+filepath.ToSlash(filepath.Join(tree, "Fixtures", "installer"))+"/"+url[7:])
			}
		}
	}
	composerContents := phpjson.MustEncode(composer, 0)
	var lockData *string
	if f.sections["LOCK"] != "" {
		data := decodeSection(t, f, "LOCK").(*phpjson.Array)
		if !data.Isset("hash") {
			sum := md5.Sum([]byte(composerContents)) // #nosec G401 -- see the import comment.
			data.SetString("hash", hex.EncodeToString(sum[:]))
		}
		encoded := phpjson.MustEncode(data, phpjson.PrettyPrint)
		lockData = &encoded
	}
	installed := "[]"
	if f.sections["INSTALLED"] != "" {
		installed = f.sections["INSTALLED"]
	}
	installedPath := filepath.Join(t.TempDir(), "installed.json")
	if err := os.WriteFile(installedPath, []byte(installed), 0o644); err != nil {
		t.Fatal(err)
	}

	var errOut bytes.Buffer
	io := &fixtureIO{IO: &ui.IO{Err: &errOut, Out: &errOut, Verbosity: ui.Normal}}
	env := func(name string) (string, bool) { return os.LookupEnv(name) }
	config := composerconfig.New(env, false, t.TempDir())
	manager := repository.NewManager(t.Context(), io, config, fileDownloader{}, os.Environ())
	var repos []repository.Repository
	if configs, ok := get(composer, "repositories").(*phpjson.Array); ok {
		named, err := repository.CreateRepos(manager, configs)
		if err != nil {
			t.Fatal(err)
		}
		for _, repo := range named {
			repos = append(repos, repo.Repo)
		}
	}
	root, rootErr := packages.RootLoader{Warn: func(n ui.Notice) { io.WriteErrorAt(ui.Normal, n.Composer) }}.Load(composer)
	if rootErr != nil && f.sections["EXPECT-EXCEPTION"] != "" {
		assertException(t, f, rootErr)
		return
	}
	if rootErr != nil {
		t.Fatal(rootErr)
	}

	file := &memoryLockFile{data: lockData}
	locker, err := lock.NewLocker(file, []byte(composerContents))
	if err != nil {
		t.Fatal(err)
	}
	if err := config.Merge(composer, composerconfig.SourceDefault); err != nil {
		t.Fatal(err)
	}
	installerConfig := resolveConfig(t, config)
	executor := &traceExecutor{}
	installer := NewInstaller(io, installerConfig, root, repos, locker, repository.NewInstalledFilesystem(installedPath), executor)
	installer.PlatformFacts = facts
	installer.Environment = Environment{
		ExtensionLoaded: func(name string) bool {
			return slices.ContainsFunc(facts.Extensions, func(loaded string) bool { return strings.EqualFold(loaded, name) })
		},
		IniPaths:    []string{"/etc/php/php.ini"},
		InTestSuite: true,
	}
	if err := applyRun(installer, f.sections["RUN"]); err != nil {
		t.Fatal(err)
	}

	code, err := installer.Run()
	if f.sections["EXPECT-EXCEPTION"] != "" {
		assertException(t, f, err)
		return
	}
	if err != nil {
		// Symfony's Application renders an uncaught exception and exits with 1.
		code = 1
	}
	output := strings.ReplaceAll(errOut.String(), "\r", "")

	wantCode := 0
	if raw := strings.TrimSpace(f.sections["EXPECT-EXIT-CODE"]); raw != "" {
		wantCode = int(phpjson.ToInt(raw))
	}
	if code != wantCode {
		t.Errorf("exit code %d, want %d\noutput:\n%s", code, wantCode, output)
	}

	switch expectLock := strings.TrimSpace(f.sections["EXPECT-LOCK"]); expectLock {
	case "":
	case "false":
		if file.writes > 0 {
			t.Errorf("the lock file was written")
		}
	default:
		want := decodeSection(t, f, "EXPECT-LOCK").(*phpjson.Array)
		got := file.written
		if got == nil {
			t.Fatalf("the lock file was not written\noutput:\n%s", output)
		}
		got = got.Clone()
		for _, key := range []string{"hash", "content-hash", "_readme", "plugin-api-version"} {
			got.DeleteString(key)
		}
		if !looseEqual(want, got) {
			t.Errorf("lock:\n got  %s\n want %s", phpjson.MustEncode(got, phpjson.ComposerFlags), phpjson.MustEncode(want, phpjson.ComposerFlags))
		}
	}

	if f.sections["EXPECT-INSTALLED"] != "" {
		want := phpjson.MustEncode(decodeSection(t, f, "EXPECT-INSTALLED"), phpjson.ComposerFlags)
		canonical, err := repository.CanonicalPackages(installer.Local)
		if err != nil {
			t.Fatal(err)
		}
		list := phpjson.NewArray()
		var dumped []*phpjson.Array
		for _, pkg := range canonical {
			data := packages.Dump(pkg)
			data.DeleteString("version_normalized")
			dumped = append(dumped, data)
		}
		slices.SortStableFunc(dumped, func(a, b *phpjson.Array) int {
			return strings.Compare(phpjson.ToString(get(a, "name")), phpjson.ToString(get(b, "name")))
		})
		for _, data := range dumped {
			list.Append(data)
		}
		if got := phpjson.MustEncode(list, phpjson.ComposerFlags); got != want {
			t.Errorf("installed:\n got  %s\n want %s", got, want)
		}
	}

	if got, want := strings.Join(executor.trace, "\n"), strings.TrimRight(f.sections["EXPECT"], " \t\n\r\x00\x0B"); got != want {
		t.Errorf("trace:\n got  %q\n want %q\noutput:\n%s", got, want, output)
	}

	expectOutput := f.sections["EXPECT-OUTPUT"]
	if optimize && f.sections["EXPECT-OUTPUT-OPTIMIZED"] != "" {
		expectOutput = f.sections["EXPECT-OUTPUT-OPTIMIZED"]
	}
	if expectOutput != "" {
		output = iniLine.ReplaceAllString(output, "__inilist__")
		output = iniRun.ReplaceAllString(output, "__inilist__\n")
		trim := " \t\n\r\x00\x0B"
		if !matchesFormat(strings.TrimRight(expectOutput, trim), strings.TrimRight(output, trim)) {
			t.Errorf("output:\n got:\n%s\n want:\n%s", strings.TrimRight(output, trim), strings.TrimRight(expectOutput, trim))
		}
	}
}

func assertException(t *testing.T, f fixture, err error) {
	t.Helper()
	want := strings.TrimRight(f.sections["EXPECT"], " \t\n\r\x00\x0B")
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("expected %s %q, got %v", strings.TrimSpace(f.sections["EXPECT-EXCEPTION"]), want, err)
	}
}

var (
	iniLine = regexp.MustCompile(`(?m)^    - .*?\.ini$`)
	iniRun  = regexp.MustCompile(`(__inilist__\r?\n)+`)
)

func resolveConfig(t *testing.T, config *composerconfig.Config) InstallerConfig {
	t.Helper()
	value := func(key string) any {
		v, err := config.Get(key, 0)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	platformOverrides, _ := value("platform").(*phpjson.Array)
	return InstallerConfig{
		Lock:                     phpjson.Truthy(value("lock")),
		Platform:                 platformOverrides,
		AllowMissingRequirements: phpjson.Truthy(value("allow-missing-requirements")),
	}
}

// applyRun sets the installer options the fixture's install or update command line selects.
func applyRun(installer *Installer, run string) error {
	fields := strings.Fields(run)
	if len(fields) == 0 || (fields[0] != "install" && fields[0] != "update") {
		return errors.New("The run command only supports install and update")
	}
	options := map[string]bool{}
	var ignoredReqs, args []string
	for _, field := range fields[1:] {
		switch {
		case strings.HasPrefix(field, "--ignore-platform-req="):
			ignoredReqs = append(ignoredReqs, strings.TrimPrefix(field, "--ignore-platform-req="))
		case strings.HasPrefix(field, "--"):
			options[strings.TrimPrefix(field, "--")] = true
		case strings.HasPrefix(field, "-"):
			// Short flags such as -v only change the console output, which the fixtures do not read.
		default:
			args = append(args, field)
		}
	}
	installer.DevMode = !options["no-dev"]
	installer.DryRun = options["dry-run"]
	switch {
	case options["ignore-platform-reqs"]:
		installer.PlatformFilter = platform.IgnoreAll()
	case len(ignoredReqs) > 0:
		installer.PlatformFilter = platform.IgnoreList(ignoredReqs)
	default:
		installer.PlatformFilter = platform.IgnoreNothing()
	}
	if fields[0] == "install" {
		return nil
	}
	var filtered []string
	for _, arg := range args {
		if arg != "lock" && arg != "nothing" && arg != "mirrors" {
			filtered = append(filtered, arg)
		}
	}
	transitive := UpdateOnlyListed
	if options["with-all-dependencies"] {
		transitive = UpdateListedWithTransitiveDeps
	} else if options["with-dependencies"] {
		transitive = UpdateListedWithTransitiveDepsNoRootRequire
	}
	installer.Update = true
	installer.Install = !options["no-install"]
	installer.UpdateMirrors = options["lock"] || len(filtered) != len(args)
	installer.SetUpdateAllowList(filtered)
	installer.UpdateAllowTransitiveDependencies = transitive
	installer.PreferStable = options["prefer-stable"]
	installer.PreferLowest = options["prefer-lowest"]
	installer.MinimalUpdate = options["minimal-changes"]
	return nil
}

// fixturePlatformFacts is a recorded probe of PHP 8.5 with 64 extensions. Composer's fixtures assume a
// realistic platform: its size shifts pool IDs, which order some learned rules in problem output.
func fixturePlatformFacts(t *testing.T) *platform.Facts {
	t.Helper()
	data, err := os.ReadFile("testdata/platform-facts.json")
	if err != nil {
		t.Fatal(err)
	}
	facts, err := platform.ParseFacts(data)
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

// fixtureIO is BufferIO with Symfony's plain formatter, which knows no <warning> or <highlight> style
// and so prints those tags.
type fixtureIO struct{ *ui.IO }

var unknownStyles = strings.NewReplacer("<warning>", `\<warning>`, "</warning>", `\</warning>`, "<highlight>", `\<highlight>`, "</highlight>", `\</highlight>`)

// Notify prints Composer's line, as the fixtures expect, through the same style rewrite.
func (f *fixtureIO) Notify(v ui.Verbosity, n ui.Notice) { f.WriteErrorAt(v, n.Composer) }

func (f *fixtureIO) WriteErrorAt(v ui.Verbosity, message string) {
	f.IO.WriteErrorAt(v, unknownStyles.Replace(message))
}

func (f *fixtureIO) Interactive() bool { return false }

func (f *fixtureIO) Ask(context.Context, ui.Question, string) (string, error) { return "", nil }

func (f *fixtureIO) Choose(_ context.Context, _ ui.Question, fallback string) (string, error) {
	return fallback, nil
}

func (f *fixtureIO) AskSecret(context.Context, ui.Question) (string, error) { return "", nil }

func (f *fixtureIO) Confirm(_ context.Context, _ ui.Question, fallback bool) (bool, error) {
	return fallback, nil
}

// fileDownloader reads the file:// URLs of the fixtures' composer repositories.
type fileDownloader struct{}

func (fileDownloader) Get(_ context.Context, url string, _ transport.Options) (*transport.Response, error) {
	body, err := os.ReadFile(strings.TrimPrefix(url, "file://")) // #nosec G304 -- fixture files.
	if err != nil {
		return nil, &transport.TransportError{Message: `The "` + url + `" file could not be downloaded`}
	}
	return &transport.Response{URL: url, Body: body}, nil
}

func (fileDownloader) OutputWarnings(string, any) bool { return false }

// memoryLockFile is the fixture's lock file mock: JSON kept in memory, every write recorded.
type memoryLockFile struct {
	data    *string
	written *phpjson.Array
	writes  int
}

func (m *memoryLockFile) Exists() bool { return m.data != nil }

func (m *memoryLockFile) Read() (*phpjson.Array, error) {
	if m.data == nil {
		return phpjson.NewArray(), nil
	}
	decoded, err := phpjson.DecodeString(*m.data, true)
	if err != nil {
		return nil, err
	}
	data, _ := decoded.(*phpjson.Array)
	return data, nil
}

func (m *memoryLockFile) Write(data *phpjson.Array) error {
	encoded := phpjson.MustEncode(data, phpjson.PrettyPrint)
	m.data, m.written = &encoded, data
	m.writes++
	return nil
}

// traceExecutor is InstallationManagerMock: it applies each operation to the local repository and
// records the operation as text.
type traceExecutor struct{ trace []string }

var htmlTag = regexp.MustCompile(`<[^>]*>`)

func (e *traceExecutor) Execute(local LocalRepository, operations []Operation, _ bool) error {
	for _, operation := range operations {
		e.trace = append(e.trace, htmlTag.ReplaceAllString(operation.Show(false), ""))
		var err error
		switch op := operation.(type) {
		case InstallOperation:
			err = local.AddPackage(packages.Clone(op.Package))
		case UpdateOperation:
			if err = local.RemovePackage(op.Initial); err == nil {
				err = addIfMissing(local, op.Target)
			}
		case UninstallOperation:
			err = local.RemovePackage(op.Package)
		case MarkAliasInstalledOperation:
			err = addIfMissing(local, op.Package)
		case MarkAliasUninstalledOperation:
			err = local.RemovePackage(op.Package)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func addIfMissing(local LocalRepository, pkg packages.Interface) error {
	has, err := local.HasPackage(pkg)
	if err != nil || has {
		return err
	}
	return local.AddPackage(packages.Clone(pkg))
}

// looseEqual is PHPUnit's assertEquals on decoded JSON: map keys in any order, lists in order, and
// scalars compared by their string form.
func looseEqual(a, b any) bool {
	aa, aIsArray := a.(*phpjson.Array)
	ba, bIsArray := b.(*phpjson.Array)
	if aIsArray || bIsArray {
		if !aIsArray || !bIsArray || aa.Len() != ba.Len() {
			return false
		}
		for _, key := range aa.Keys() {
			av, _ := aa.Get(key)
			bv, ok := ba.Get(key)
			if !ok || !looseEqual(av, bv) {
				return false
			}
		}
		return true
	}
	if a == nil || b == nil {
		return a == b
	}
	if ab, ok := a.(bool); ok {
		return ab == phpjson.Truthy(b)
	}
	if bb, ok := b.(bool); ok {
		return bb == phpjson.Truthy(a)
	}
	return phpjson.ToString(a) == phpjson.ToString(b)
}

// matchesFormat is PHPUnit's assertStringMatchesFormat.
func matchesFormat(format, s string) bool {
	var pattern strings.Builder
	pattern.WriteString(`(?s)\A`)
	for i := 0; i < len(format); i++ {
		if format[i] != '%' || i+1 == len(format) {
			pattern.WriteString(regexp.QuoteMeta(format[i : i+1]))
			continue
		}
		i++
		switch format[i] {
		case '%':
			pattern.WriteString("%")
		case 'e':
			pattern.WriteString(regexp.QuoteMeta(string(os.PathSeparator)))
		case 's':
			pattern.WriteString(`[^\r\n]+`)
		case 'S':
			pattern.WriteString(`[^\r\n]*`)
		case 'a':
			pattern.WriteString(`.+`)
		case 'A':
			pattern.WriteString(`.*`)
		case 'w':
			pattern.WriteString(`\s*`)
		case 'i':
			pattern.WriteString(`[+-]?\d+`)
		case 'd':
			pattern.WriteString(`\d+`)
		case 'x':
			pattern.WriteString(`[0-9a-fA-F]+`)
		case 'f':
			pattern.WriteString(`[+-]?\.?\d+\.?\d*(?:[Ee][+-]?\d+)?`)
		case 'c':
			pattern.WriteString(`.`)
		default:
			pattern.WriteString(regexp.QuoteMeta(format[i-1 : i+1]))
		}
	}
	pattern.WriteString(`\z`)
	return regexp.MustCompile(pattern.String()).MatchString(s)
}

type failingLockFile struct{ err error }

func (f failingLockFile) Exists() bool                  { return true }
func (f failingLockFile) Read() (*phpjson.Array, error) { return nil, f.err }
func (f failingLockFile) Write(*phpjson.Array) error    { return nil }

// Composer's full update ignores only a lock file that is not valid JSON; any other read error aborts.
func TestInstallerFullUpdateIgnoresOnlyLockParseErrors(t *testing.T) {
	t.Setenv("COMPOSER_TESTS_ARE_RUNNING", "1")
	facts := fixturePlatformFacts(t)
	update := func(readErr error) error {
		composer := phpjson.Pair("name", "root/root")
		composer.SetString("version", "1.0.0")
		root, err := packages.RootLoader{}.Load(composer)
		if err != nil {
			t.Fatal(err)
		}
		locker, err := lock.NewLocker(failingLockFile{readErr}, []byte(phpjson.MustEncode(composer, 0)))
		if err != nil {
			t.Fatal(err)
		}
		io := &fixtureIO{IO: &ui.IO{Err: &bytes.Buffer{}, Out: &bytes.Buffer{}, Verbosity: ui.Normal}}
		local := repository.NewInstalledFilesystem(filepath.Join(t.TempDir(), "installed.json"))
		installer := NewInstaller(io, InstallerConfig{Lock: true}, root, nil, locker, local, &traceExecutor{})
		installer.PlatformFacts = facts
		installer.Update, installer.DryRun = true, true
		_, err = installer.Run()
		return err
	}

	if err := update(&jsonfile.ParsingError{Message: `"./composer.lock" does not contain valid JSON`}); err != nil {
		t.Errorf("a lock parse error stopped the update: %v", err)
	}
	readErr := errors.New(`The file "./composer.lock" is not readable.`)
	if err := update(readErr); !errors.Is(err, readErr) {
		t.Errorf("got %v, want the read error", err)
	}
}

// Composer's createRepositorySet looks one level into a composite additional fixed repository.
func TestIsInstalledRepositoryLooksInsideComposites(t *testing.T) {
	installed := repository.NewInstalledArray()
	array, _ := repository.NewArray()
	if !isInstalledRepository(repository.NewComposite(array, installed)) {
		t.Error("a composite holding an installed repository was not treated as installed")
	}
	if isInstalledRepository(repository.NewComposite(array)) {
		t.Error("a composite without an installed repository was treated as installed")
	}
}
