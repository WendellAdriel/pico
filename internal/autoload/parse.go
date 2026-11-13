package autoload

import (
	"crypto/md5" // #nosec G501 -- Composer's file identifiers are MD5 hashes.
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpsort"
)

// entry is one row of Composer's package map: a package and its install path. Root is the root package,
// whose path is the project itself; a package without a path (a metapackage) contributes no autoloading.
type entry struct {
	pkg     packages.Interface
	path    string
	hasPath bool
	root    bool
}

// autoloads is what parseAutoloads returns.
type autoloads struct {
	psr0, psr4 *phpjson.Array // namespace => list of paths
	classmap   []string
	files      *phpjson.Array // identifier => path
	exclude    []string       // classmap exclusion patterns
}

// validatePackage rejects the autoload settings Composer refuses to dump.
func validatePackage(pkg packages.Interface) error {
	autoload, _ := pkg.Data().Autoload.(*phpjson.Array)
	psr4, _ := phpjson.Path(autoload, "psr-4").(*phpjson.Array)
	if psr4 == nil || psr4.Len() == 0 {
		return nil
	}
	if pkg.Data().CleanTargetDir() != nil {
		return fmt.Errorf("PSR-4 autoloading is incompatible with the target-dir property, remove the target-dir in package '%s'.", pkg.Name())
	}
	for _, namespace := range psr4.Keys() {
		ns := namespace.String()
		if ns != "" && !strings.HasSuffix(ns, `\`) {
			return fmt.Errorf("psr-4 namespaces must end with a namespace separator, '%s' does not, use '%s\\'.", ns, ns)
		}
	}
	return nil
}

// parseAutoloads is AutoloadGenerator::parseAutoloads. devNames filters out those dev packages; with
// filterDev and no names, packages the root does not require are filtered out instead.
func (g *generator) parseAutoloads(packageMap []entry, filterDev bool, devNames []string) autoloads {
	root, rest := packageMap[0], packageMap[1:]
	switch {
	case !filterDev:
	case len(devNames) > 0:
		rest = slices.DeleteFunc(slices.Clone(rest), func(e entry) bool { return slices.Contains(devNames, e.pkg.Name()) })
	default:
		rest = filterPackageMap(rest, root.pkg)
	}
	sorted := append(sortPackageMap(rest), root)
	reversed := slices.Clone(sorted)
	slices.Reverse(reversed)

	result := autoloads{
		psr0:  g.parseType(reversed, "psr-0").(*phpjson.Array),
		psr4:  g.parseType(reversed, "psr-4").(*phpjson.Array),
		files: g.parseType(sorted, "files").(*phpjson.Array),
	}
	result.classmap = listOf(g.parseType(reversed, "classmap"))
	result.exclude = listOf(g.parseType(sorted, "exclude-from-classmap"))
	result.psr0 = krsort(result.psr0)
	result.psr4 = krsort(result.psr4)
	return result
}

func listOf(v any) []string {
	var list []string
	for _, value := range v.(*phpjson.Array).Values() {
		list = append(list, value.(string))
	}
	return list
}

// krsort orders string keys from highest to lowest, as PHP compares non-numeric strings.
func krsort(a *phpjson.Array) *phpjson.Array {
	keys := a.Keys()
	slices.SortStableFunc(keys, func(x, y phpjson.Key) int { return -packages.CompareStrings(x.String(), y.String()) })
	sorted := phpjson.NewArray()
	for _, key := range keys {
		value, _ := a.Get(key)
		sorted.Set(key, value)
	}
	return sorted
}

// parseType is parseAutoloadsType.
func (g *generator) parseType(packageMap []entry, kind string) any {
	result := phpjson.NewArray()
	for _, e := range packageMap {
		if !e.hasPath {
			continue
		}
		installPath := e.path
		data := e.pkg.Data()
		autoload, _ := data.Autoload.(*phpjson.Array)
		if g.devMode && e.root {
			devAutoload, _ := data.DevAutoload.(*phpjson.Array)
			autoload = mergeRecursive(autoload, devAutoload)
		}
		section, ok := phpjson.Path(autoload, kind).(*phpjson.Array)
		if !ok {
			continue
		}
		targetDir := data.CleanTargetDir()
		if targetDir != nil && !e.root {
			installPath = installPath[:max(len(installPath)-len("/"+*targetDir), 0)]
		}
		for _, key := range section.Keys() {
			namespace := key.String()
			if kind == "psr-4" || kind == "psr-0" {
				namespace = strings.TrimLeft(namespace, `\`)
			}
			value, _ := section.Get(key)
			for _, path := range stringList(value) {
				if (kind == "files" || kind == "classmap" || kind == "exclude-from-classmap") && targetDir != nil && phpjson.Truthy(*targetDir) &&
					!fsutil.IsReadable(installPath+"/"+path) {
					if e.root {
						path = strings.TrimLeft(rootTargetDir(*targetDir).ReplaceAllString(strings.TrimLeft(path, `\/`), ""), `\/`)
					} else {
						path = *targetDir + "/" + path
					}
				}
				if kind == "exclude-from-classmap" {
					var pattern string
					pattern, installPath = g.exclusionPattern(path, installPath)
					if pattern != "" {
						result.Append(pattern)
					}
					continue
				}
				relativePath := installPath + "/" + path
				if installPath == "" {
					relativePath = path
					if path == "" {
						relativePath = "."
					}
				}
				switch kind {
				case "files":
					result.SetString(fileIdentifier(e.pkg, path), relativePath)
				case "classmap":
					result.Append(relativePath)
				default:
					paths, _ := result.GetString(namespace)
					list, _ := paths.(*phpjson.Array)
					if list == nil {
						list = phpjson.NewArray()
						result.SetString(namespace, list)
					}
					list.Append(relativePath)
				}
			}
		}
	}
	return result
}

// stringList is (array) $paths for autoload values, which are strings or lists of strings.
func stringList(v any) []string {
	switch v := v.(type) {
	case *phpjson.Array:
		var list []string
		for _, item := range v.Values() {
			list = append(list, phpjson.ToString(item))
		}
		return list
	case nil:
		return nil
	}
	return []string{phpjson.ToString(v)}
}

// rootTargetDir matches the root package's target-dir at the start of a path, with either separator.
func rootTargetDir(targetDir string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")
	start := 0
	for i := 0; i < len(targetDir); i++ {
		if targetDir[i] == '/' || targetDir[i] == '\\' {
			b.WriteString(regexp.QuoteMeta(targetDir[start:i]) + `[\\/]`)
			start = i + 1
		}
	}
	b.WriteString(regexp.QuoteMeta(targetDir[start:]))
	return regexp.MustCompile(b.String())
}

// fileIdentifier is getFileIdentifier: md5 of the package name and the path.
func fileIdentifier(pkg packages.Interface, path string) string {
	sum := md5.Sum([]byte(pkg.Name() + ":" + path)) // #nosec G401 -- an identifier, not a security check.
	return hex.EncodeToString(sum[:])
}

// filterPackageMap keeps the packages the root package requires, directly or through other packages.
func filterPackageMap(packageMap []entry, root packages.Interface) []entry {
	byName := map[string]packages.Interface{}
	replacedBy := map[string]string{}
	for _, e := range packageMap {
		byName[e.pkg.Name()] = e.pkg
		for _, link := range e.pkg.Links(packages.Replace) {
			replacedBy[link.Target] = e.pkg.Name()
		}
	}
	include := map[string]bool{}
	var add func(pkg packages.Interface)
	add = func(pkg packages.Interface) {
		for _, link := range pkg.Links(packages.Require) {
			target := link.Target
			if replacement, ok := replacedBy[target]; ok {
				target = replacement
			}
			if include[target] {
				continue
			}
			include[target] = true
			if required, ok := byName[target]; ok {
				add(required)
			}
		}
	}
	add(root)
	return slices.DeleteFunc(slices.Clone(packageMap), func(e entry) bool {
		return !slices.ContainsFunc(e.pkg.Names(true), func(name string) bool { return include[name] })
	})
}

// sortPackageMap is PackageSorter::sortPackages: packages others depend on come first.
func sortPackageMap(packageMap []entry) []entry {
	usage := map[string][]string{}
	for _, e := range packageMap {
		links := e.pkg.Links(packages.Require)
		if e.root {
			links = append(slices.Clone(links), e.pkg.Links(packages.DevRequire)...)
		}
		for _, link := range links {
			usage[link.Target] = append(usage[link.Target], e.pkg.Name())
		}
	}
	computing := map[string]bool{}
	computed := map[string]int{}
	var importance func(name string) int
	importance = func(name string) int {
		if weight, ok := computed[name]; ok {
			return weight
		}
		if computing[name] {
			return 0
		}
		computing[name] = true
		weight := 0
		for _, user := range usage[name] {
			weight -= 1 - importance(user)
		}
		delete(computing, name)
		computed[name] = weight
		return weight
	}
	type weighted struct {
		name   string
		weight int
		entry  entry
	}
	list := make([]weighted, 0, len(packageMap))
	for _, e := range packageMap {
		list = append(list, weighted{e.pkg.Name(), importance(e.pkg.Name()), e})
	}
	phpsort.Usort(list, func(a, b weighted) int {
		if a.weight != b.weight {
			return a.weight - b.weight
		}
		return phpsort.Strnatcasecmp(a.name, b.name)
	})
	sorted := make([]entry, len(list))
	for i, w := range list {
		sorted[i] = w.entry
	}
	return sorted
}

// mergeRecursive is array_merge_recursive for two decoded arrays.
func mergeRecursive(a, b *phpjson.Array) *phpjson.Array {
	result := phpjson.NewArray()
	for _, src := range []*phpjson.Array{a, b} {
		if src == nil {
			continue
		}
		mergeInto(result, src)
	}
	return result
}

func mergeInto(dest, src *phpjson.Array) {
	for _, key := range src.Keys() {
		value, _ := src.Get(key)
		if key.IsInt() {
			dest.Append(value)
			continue
		}
		existing, ok := dest.Get(key)
		if !ok {
			dest.Set(key, value)
			continue
		}
		merged, isArray := existing.(*phpjson.Array)
		if isArray {
			merged = merged.Clone()
		} else {
			merged = phpjson.List(existing)
		}
		if nested, ok := value.(*phpjson.Array); ok {
			mergeInto(merged, nested)
		} else {
			merged.Append(value)
		}
		dest.Set(key, merged)
	}
}
