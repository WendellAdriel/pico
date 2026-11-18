package repository

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpruntime"
	"github.com/WendellAdriel/pico/internal/phpsort"
)

// InstallPaths gives a package's install path, as InstallationManager::getInstallPath: relative to the
// working directory or absolute, and "" for a package without files, such as a metapackage.
type InstallPaths interface {
	InstallPath(pkg packages.Interface) (string, error)
}

// Write is FilesystemRepository::write: installed.json with every canonical package, and for the installed
// repository installed.php and InstalledVersions.php beside it. cwd is the project directory.
func (r *Filesystem) Write(devMode bool, paths InstallPaths, cwd string) error {
	repoDir := filepath.Dir(r.file.Path)
	if err := os.MkdirAll(repoDir, 0o777); err != nil { // #nosec G301 -- PHP's mkdir default; the umask applies.
		return err
	}
	realDir, err := filepath.EvalSymlinks(repoDir)
	if err != nil {
		return err
	}
	if realDir, err = filepath.Abs(realDir); err != nil {
		return err
	}
	repoDir = fsutil.NormalizePath(realDir)

	canonical, err := CanonicalPackages(r)
	if err != nil {
		return err
	}
	installPaths := map[string]*string{}
	var dumped []*phpjson.Array
	var devNames []string
	for _, pkg := range canonical {
		data := packages.Dump(pkg)
		if r.RemoveRestorableHeaders != nil {
			data = r.RemoveRestorableHeaders(pkg, data)
		}
		path, err := paths.InstallPath(pkg)
		if err != nil {
			return err
		}
		var installPath *string
		if path != "" {
			if !fsutil.IsAbsolutePath(path) {
				path = cwd + "/" + path
			}
			shortest := fsutil.FindShortestPath(repoDir, fsutil.NormalizePath(path), true, false)
			installPath = &shortest
		}
		installPaths[pkg.Name()] = installPath
		data.SetString("install-path", nullable(installPath))
		dumped = append(dumped, data)
		if slices.Contains(r.DevPackageNames, pkg.Name()) {
			devNames = append(devNames, pkg.Name())
		}
	}
	slices.Sort(devNames)
	slices.SortFunc(dumped, func(a, b *phpjson.Array) int {
		return strings.Compare(phpjson.ToString(get(a, "name")), phpjson.ToString(get(b, "name")))
	})
	list := phpjson.NewArray()
	for _, data := range dumped {
		list.Append(data)
	}
	names := phpjson.NewArray()
	for _, name := range devNames {
		names.Append(name)
	}
	data := phpjson.NewArray()
	data.SetString("packages", list)
	data.SetString("dev", devMode)
	data.SetString("dev-package-names", names)
	if err := r.file.Write(data); err != nil {
		return err
	}
	r.inFile = canonical
	if r.RootPackage == nil {
		return nil
	}
	versions, err := r.installedVersions(installPaths, devMode, repoDir, cwd)
	if err != nil {
		return err
	}
	if err := fsutil.FilePutContentsIfModified(filepath.Join(repoDir, "installed.php"), []byte("<?php return "+phpCode(versions, 0)+";\n")); err != nil {
		return err
	}
	return fsutil.FilePutContentsIfModified(filepath.Join(repoDir, "InstalledVersions.php"), phpruntime.InstalledVersions)
}

func nullable(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

// installedVersions is generateInstalledVersions: the data InstalledVersions answers from at runtime.
func (r *Filesystem) installedVersions(installPaths map[string]*string, devMode bool, repoDir, cwd string) (*phpjson.Array, error) {
	all, err := r.Packages()
	if err != nil {
		return nil, err
	}
	all = append(all, r.RootPackage)
	root := r.RootPackage
	for {
		alias, ok := root.(*packages.Alias)
		if !ok {
			break
		}
		root = alias.AliasOf()
		all = append(all, root)
	}
	dev := map[string]bool{}
	for _, name := range r.DevPackageNames {
		dev[name] = true
	}
	realCwd, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return nil, err
	}
	rootPath := fsutil.FindShortestPath(repoDir, fsutil.NormalizePath(realCwd), true, false)

	versions := phpjson.NewArray()
	for _, pkg := range all {
		if _, alias := pkg.(*packages.Alias); alias {
			continue
		}
		installPath := installPaths[pkg.Name()]
		if pkg.Data().Kind == packages.KindRoot {
			installPath = &rootPath
		}
		versions.SetString(pkg.Name(), installedPackage(pkg, installPath, dev[pkg.Name()]))
	}
	for _, pkg := range all {
		addVirtual(versions, pkg, packages.Replace, "replaced", dev[pkg.Name()])
		addVirtual(versions, pkg, packages.Provide, "provided", dev[pkg.Name()])
	}
	rootData := rootVersion(root, &rootPath, devMode)
	for _, pkg := range all {
		if _, alias := pkg.(*packages.Alias); !alias {
			continue
		}
		appendString(entry(versions, pkg.Name()), "aliases", pkg.PrettyVersion())
		if pkg.Data().Kind == packages.KindRoot {
			appendString(rootData, "aliases", pkg.PrettyVersion())
		}
	}
	versions = sortKeys(versions)
	for _, key := range versions.Keys() {
		value, _ := versions.Get(key)
		for _, field := range []string{"aliases", "replaced", "provided"} {
			if list, ok := value.(*phpjson.Array).GetString(field); ok {
				value.(*phpjson.Array).SetString(field, naturalSorted(list.(*phpjson.Array)))
			}
		}
	}
	result := phpjson.NewArray()
	result.SetString("root", rootData)
	result.SetString("versions", versions)
	return result, nil
}

// installedPackage is dumpInstalledPackage.
func installedPackage(pkg packages.Interface, installPath *string, devRequirement bool) *phpjson.Array {
	data := phpjson.NewArray()
	data.SetString("pretty_version", pkg.PrettyVersion())
	data.SetString("version", pkg.Version())
	data.SetString("reference", installedReference(pkg.Data()))
	data.SetString("type", pkg.Data().PackageType())
	data.SetString("install_path", nullable(installPath))
	data.SetString("aliases", phpjson.NewArray())
	data.SetString("dev_requirement", devRequirement)
	return data
}

func rootVersion(root packages.Interface, installPath *string, devMode bool) *phpjson.Array {
	dumped := installedPackage(root, installPath, false)
	data := phpjson.NewArray()
	data.SetString("name", root.Name())
	for _, key := range []string{"pretty_version", "version", "reference", "type", "install_path", "aliases"} {
		value, _ := dumped.GetString(key)
		data.SetString(key, value)
	}
	data.SetString("dev", devMode)
	return data
}

// installedReference is the reference of the installation source, or else the source or dist reference.
func installedReference(p *packages.Package) any {
	var reference *string
	if p.InstallationSource != nil && *p.InstallationSource != "" {
		if *p.InstallationSource == "source" {
			reference = p.SourceReference
		} else {
			reference = p.DistReference
		}
	}
	if reference != nil {
		return *reference
	}
	for _, candidate := range []*string{p.SourceReference, p.DistReference} {
		if candidate != nil && phpjson.Truthy(*candidate) {
			return *candidate
		}
	}
	return nil
}

// addVirtual records the names a package replaces or provides, skipping platform packages, which
// cannot be checked for at runtime.
func addVirtual(versions *phpjson.Array, pkg packages.Interface, linkType, field string, isDev bool) {
	for _, link := range pkg.Links(linkType) {
		if packages.IsPlatformPackage(link.Target) {
			continue
		}
		target := entry(versions, link.Target)
		if current, ok := target.GetString("dev_requirement"); !ok || current == nil {
			target.SetString("dev_requirement", isDev)
		} else if !isDev {
			target.SetString("dev_requirement", false)
		}
		constraint := link.PrettyConstraint
		if constraint == "self.version" {
			constraint = pkg.PrettyVersion()
		}
		list, _ := target.GetString(field)
		existing, _ := list.(*phpjson.Array)
		if existing == nil || !slices.Contains(existing.Values(), any(constraint)) {
			appendString(target, field, constraint)
		}
	}
}

func entry(versions *phpjson.Array, name string) *phpjson.Array {
	if value, ok := versions.GetString(name); ok {
		return value.(*phpjson.Array)
	}
	created := phpjson.NewArray()
	versions.SetString(name, created)
	return created
}

func appendString(data *phpjson.Array, field, value string) {
	list, ok := data.GetString(field)
	if !ok {
		list = phpjson.NewArray()
		data.SetString(field, list)
	}
	list.(*phpjson.Array).Append(value)
}

func sortKeys(a *phpjson.Array) *phpjson.Array {
	keys := a.Keys()
	slices.SortFunc(keys, func(x, y phpjson.Key) int { return cmp.Compare(x.String(), y.String()) })
	sorted := phpjson.NewArray()
	for _, key := range keys {
		value, _ := a.Get(key)
		sorted.SetString(key.String(), value)
	}
	return sorted
}

// naturalSorted is sort($list, SORT_NATURAL), which renumbers the list.
func naturalSorted(list *phpjson.Array) *phpjson.Array {
	values := list.Values()
	phpsort.Usort(values, func(a, b any) int { return phpsort.Strnatcmp(phpjson.ToString(a), phpjson.ToString(b)) })
	sorted := phpjson.NewArray()
	for _, v := range values {
		sorted.Append(v)
	}
	return sorted
}

// phpCode is FilesystemRepository::dumpToPhpCode: the array as PHP source, with relative install paths
// written as __DIR__ expressions so the vendor directory can move.
func phpCode(data *phpjson.Array, level int) string {
	var b strings.Builder
	b.WriteString("array(\n")
	level++
	for _, key := range data.Keys() {
		value, _ := data.Get(key)
		b.WriteString(strings.Repeat("    ", level))
		if key.IsInt() {
			b.WriteString(key.String() + " => ")
		} else {
			b.WriteString(phpjson.VarExport(key.String(), "") + " => ")
		}
		switch v := value.(type) {
		case *phpjson.Array:
			if v.Len() == 0 {
				b.WriteString("array(),\n")
			} else {
				b.WriteString(phpCode(v, level))
			}
		case string:
			if key.String() == "install_path" && !fsutil.IsAbsolutePath(v) {
				b.WriteString("__DIR__ . " + phpjson.VarExport("/"+v, "") + ",\n")
			} else {
				b.WriteString(phpjson.VarExport(v, "") + ",\n")
			}
		case bool:
			b.WriteString(phpjson.VarExport(v, "") + ",\n")
		case nil:
			b.WriteString("null,\n")
		}
	}
	b.WriteString(strings.Repeat("    ", level-1) + ")")
	if level-1 != 0 {
		b.WriteString(",\n")
	}
	return b.String()
}
