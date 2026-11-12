package resolve

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/testphp"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

const dependencyResolverFixtures = "tests/Composer/Test/DependencyResolver/Fixtures"

// fixturePackages loads package arrays as the fixture harnesses do with ArrayLoader(null, true),
// remembering the packages that carry an "id" so results can name them.
type fixturePackages struct {
	t   *testing.T
	ids map[packages.Interface]string
}

func (f *fixturePackages) load(data any) packages.Interface {
	f.t.Helper()
	config := data.(*phpjson.Array).Clone()
	id, _ := config.GetString("id")
	config.DeleteString("id")
	pkg, err := packages.Loader{LoadOptions: true}.Load(config, packages.KindComplete)
	if err != nil {
		f.t.Fatal(err)
	}
	if phpjson.Truthy(id) {
		name := fmt.Sprint(id)
		for _, existing := range f.ids {
			if existing == name {
				f.t.Fatalf("duplicate package id %s", name)
			}
		}
		f.ids[pkg] = name
	}
	return pkg
}

func decodeSection(t *testing.T, f fixture, section string) any {
	t.Helper()
	value, err := phpjson.DecodeString(f.sections[section], true)
	if err != nil {
		t.Fatalf("%s %s: %v", f.name, section, err)
	}
	return value
}

func arrayValues(v any) []any {
	if a, ok := v.(*phpjson.Array); ok {
		return a.Values()
	}
	return nil
}

func stringList(v any) []string {
	var out []string
	for _, item := range arrayValues(v) {
		out = append(out, fmt.Sprint(item))
	}
	return out
}

func parseConstraint(t *testing.T, constraint string) version.Constraint {
	t.Helper()
	parsed, err := version.ParseConstraints(constraint)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

// writeFixtureTree copies the fixture directory to a temporary one, for the path repositories it holds.
func writeFixtureTree(t *testing.T, files map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestPoolBuilderFixtures(t *testing.T) {
	known := map[string]bool{"TEST": true, "ROOT": false, "REQUEST": true, "FIXED": false, "PACKAGE-REPOS": true, "EXPECT": true, "EXPECT-OPTIMIZED": false}
	dir := dependencyResolverFixtures + "/poolbuilder"
	fixtures := loadFixtures(t, dir, known)
	t.Chdir(writeFixtureTree(t, testphp.SourceFiles(t, dir)))
	for _, f := range fixtures {
		t.Run(f.name, func(t *testing.T) { runPoolBuilderFixture(t, f) })
	}
}

func runPoolBuilderFixture(t *testing.T, f fixture) {
	loader := &fixturePackages{t: t, ids: map[packages.Interface]string{}}
	root := phpjson.NewObject()
	if f.sections["ROOT"] != "" {
		root, _ = decodeSection(t, f, "ROOT").(*phpjson.Array)
	}
	minimumStability := "stable"
	if s, ok := root.GetString("minimum-stability"); ok && phpjson.Truthy(s) {
		minimumStability = s.(string)
	}
	flags := phpjson.NewObject()
	if raw, ok := root.GetString("stability-flags"); ok && phpjson.Truthy(raw) {
		for _, key := range raw.(*phpjson.Array).Keys() {
			stability, _ := raw.(*phpjson.Array).Get(key)
			priority, known := packages.Stabilities[stability.(string)]
			if !known {
				t.Fatalf("invalid stability %v", stability)
			}
			flags.Set(key, int64(priority))
		}
	}
	var aliases []packages.RootAlias
	for _, raw := range arrayValues(get(root, "aliases")) {
		alias := raw.(*phpjson.Array)
		pkgName, _ := alias.GetString("package")
		ver, _ := alias.GetString("version")
		as, _ := alias.GetString("alias")
		normalized, err := version.Normalize(ver.(string))
		if err != nil {
			t.Fatal(err)
		}
		aliasNormalized, err := version.Normalize(as.(string))
		if err != nil {
			t.Fatal(err)
		}
		aliases = append(aliases, packages.RootAlias{Package: pkgName.(string), Version: normalized, Alias: as.(string), AliasNormalized: aliasNormalized})
	}
	references := map[string]string{}
	if raw, ok := get(root, "references").(*phpjson.Array); ok {
		for _, key := range raw.Keys() {
			value, _ := raw.Get(key)
			references[key.String()] = value.(string)
		}
	}

	set := NewRepositorySet(minimumStability, flags, aliases, references, nil, nil)
	for _, raw := range arrayValues(decodeSection(t, f, "PACKAGE-REPOS")) {
		repoData := raw.(*phpjson.Array)
		if repoData.Isset("type") {
			repo, err := repository.NewPath(t.Context(), repoData, nil, os.Environ())
			if err != nil {
				t.Fatal(err)
			}
			addRepository(t, set, repo)
			continue
		}
		array, _ := repository.NewArray()
		pkgsData := repoData
		if repoData.Isset("canonical") || repoData.Isset("only") || repoData.Isset("exclude") {
			options := repoData.Clone()
			pkgsData = get(options, "packages").(*phpjson.Array)
			options.DeleteString("packages")
			filter, err := repository.NewFilter(array, options)
			if err != nil {
				t.Fatal(err)
			}
			addRepository(t, set, filter)
		} else {
			addRepository(t, set, array)
		}
		for _, pkgData := range pkgsData.Values() {
			if err := array.AddPackage(loader.load(pkgData)); err != nil {
				t.Fatal(err)
			}
		}
	}
	locked := repository.NewLock()
	addRepository(t, set, locked)

	requestData := decodeSection(t, f, "REQUEST").(*phpjson.Array)
	for _, raw := range arrayValues(get(requestData, "locked")) {
		if err := locked.AddPackage(loader.load(raw)); err != nil {
			t.Fatal(err)
		}
	}
	request := NewRequest(locked)
	requires := get(requestData, "require").(*phpjson.Array)
	for _, key := range requires.Keys() {
		constraint, _ := requires.Get(key)
		if err := request.RequireName(key.String(), parseConstraint(t, constraint.(string))); err != nil {
			t.Fatal(err)
		}
	}
	if allow, ok := get(requestData, "allowList").(*phpjson.Array); ok {
		transitive := UpdateOnlyListed
		if phpjson.Truthy(get(requestData, "allowTransitiveDepsNoRootRequire")) {
			transitive = UpdateListedWithTransitiveDepsNoRootRequire
		}
		if phpjson.Truthy(get(requestData, "allowTransitiveDeps")) {
			transitive = UpdateListedWithTransitiveDeps
		}
		request.SetUpdateAllowList(stringList(allow), transitive)
	}
	if f.sections["FIXED"] != "" {
		for _, raw := range arrayValues(decodeSection(t, f, "FIXED")) {
			request.FixPackage(loader.load(raw))
		}
	}

	pool, err := set.CreatePool(request, PoolOptions{})
	if err != nil {
		t.Fatal(err)
	}
	expect := stringList(decodeSection(t, f, "EXPECT"))
	assertPoolPackages(t, "unoptimized", pool, loader.ids, expect)

	expectOptimized := expect
	if f.sections["EXPECT-OPTIMIZED"] != "" {
		expectOptimized = stringList(decodeSection(t, f, "EXPECT-OPTIMIZED"))
	}
	optimized := NewPoolOptimizer(NewDefaultPolicy(false, false, nil)).Optimize(request, pool)
	assertPoolPackages(t, "optimized", optimized, loader.ids, expectOptimized)
}

func get(a *phpjson.Array, key string) any {
	if a == nil {
		return nil
	}
	v, _ := a.GetString(key)
	return v
}

func assertPoolPackages(t *testing.T, what string, pool *Pool, ids map[packages.Interface]string, want []string) {
	t.Helper()
	var got []string
	for i := 1; i <= pool.Count(); i++ {
		got = append(got, describePoolPackage(pool.PackageByID(i), ids))
	}
	sort.Strings(got)
	want = slices.Clone(want)
	sort.Strings(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s pool:\n got  %s\n want %s", what, strings.Join(got, "\n      "), strings.Join(want, "\n      "))
	}
}

// describePoolPackage is PoolBuilderTest::getPackageResultSet's label for one package.
func describePoolPackage(pkg packages.Interface, ids map[packages.Interface]string) string {
	if id, ok := ids[pkg]; ok {
		return id
	}
	suffix := ""
	if ref := pkg.Data().SourceReference; ref != nil && *ref != "" && *ref != "0" {
		suffix = "#" + *ref
	}
	if _, ok := pkg.Repository().(*repository.Lock); ok {
		suffix += " (locked)"
	}
	if alias, ok := pkg.(*packages.Alias); ok {
		if id, ok := ids[alias.AliasOf()]; ok {
			return pkg.Name() + "-" + pkg.Version() + suffix + " (alias of " + id + ")"
		}
		return pkg.Name() + "-" + pkg.Version() + suffix + " (alias of " + alias.AliasOf().Version() + ")"
	}
	return pkg.Name() + "-" + pkg.Version() + suffix
}

func addRepository(t *testing.T, set *RepositorySet, repo repository.Repository) {
	t.Helper()
	if err := set.AddRepository(repo); err != nil {
		t.Fatal(err)
	}
}

type recordedLine struct {
	stdout  bool
	level   ui.Verbosity
	message string
}

type recordingIO struct{ lines []recordedLine }

func (r *recordingIO) WriteAt(v ui.Verbosity, message string) {
	r.lines = append(r.lines, recordedLine{true, v, message})
}

func (r *recordingIO) WriteErrorAt(v ui.Verbosity, message string) {
	r.lines = append(r.lines, recordedLine{false, v, message})
}

// Composer writes the pool timing to stderr and the optimizer summary to stdout.
func TestPoolBuilderWritesComposersStreams(t *testing.T) {
	repo, _ := repository.NewArray()
	for _, v := range []string{"1.0.0", "1.0.1", "1.0.2"} {
		if err := repo.AddPackage(testPackage(t, "a/a", v)); err != nil {
			t.Fatal(err)
		}
	}
	locked := repository.NewLock()
	request := NewRequest(locked)
	if err := request.RequireName("a/a", vc(t, ">=", "1.0")); err != nil {
		t.Fatal(err)
	}
	set := NewRepositorySet("stable", nil, nil, nil, nil, nil)
	addRepository(t, set, repo)
	addRepository(t, set, locked)
	io := &recordingIO{}
	if _, err := set.CreatePool(request, PoolOptions{IO: io, Optimizer: NewPoolOptimizer(NewDefaultPolicy(false, false, nil))}); err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, line := range io.lines {
		stream := "stderr"
		if line.stdout {
			stream = "stdout"
		}
		message := regexp.MustCompile(`[0-9.E-]+s$|[0-9.]+ seconds$`).ReplaceAllString(line.message, "<time>")
		got = append(got, fmt.Sprintf("%s %d %s", stream, line.level, message))
	}
	want := []string{
		fmt.Sprintf("stderr %d Built pool in <time>", ui.Debug),
		fmt.Sprintf("stderr %d Running pool optimizer.", ui.Debug),
		fmt.Sprintf("stdout %d Pool optimizer completed in <time>", ui.VeryVerbose),
		fmt.Sprintf("stdout %d <info>Found 3 package versions referenced in your dependency graph. 2 (67%%) were optimized away.</info>", ui.VeryVerbose),
	}
	if !slices.Equal(got, want) {
		t.Errorf("lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
