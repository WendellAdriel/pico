package patches

import (
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Output receives the messages the plugin writes, on stdout as its io->write does.
type Output interface {
	WriteAt(v ui.Verbosity, message string)
}

// emit reports e to an Output that draws events, or prints its line on stdout.
func emit(out Output, e ui.Event) {
	e.Stdout = true
	if emitter, ok := out.(interface{ Emit(e ui.Event) }); ok {
		emitter.Emit(e)
		return
	}
	if e.Text != "" {
		out.WriteAt(ui.Normal, e.Text)
	}
}

// Sources are what the resolvers read.
type Sources struct {
	// Extra is the root package's extra.
	Extra *phpjson.Array
	// Dir is the project directory, where relative patch paths and the patches file are found.
	Dir string
	// LockData returns composer.lock's data, or nil when the project has no lock.
	LockData func() (*phpjson.Array, error)
}

// resolve is Resolver::loadFromResolvers with the plugin's three resolvers, in order.
func resolve(out Output, config Config, sources Sources) (*Collection, error) {
	c := NewCollection()
	for _, r := range []struct {
		class string
		run   func(Output, Config, Sources, *Collection) error
	}{
		{rootResolver, resolveRoot},
		{patchesFileResolver, resolvePatchesFile},
		{dependenciesResolver, resolveDependencies},
	} {
		if slices.Contains(config.DisableResolvers, r.class) {
			out.WriteAt(ui.Verbose, "<info>  - Skipping resolver "+r.class+"</info>")
			continue
		}
		if err := r.run(out, config, sources, c); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// resolveRoot is the RootComposer resolver: the root package's extra.patches.
func resolveRoot(out Output, _ Config, sources Sources, c *Collection) error {
	defs, _ := phpjson.Path(sources.Extra, "patches").(*phpjson.Array)
	if defs == nil || defs.Len() == 0 {
		return nil
	}
	emit(out, ui.Event{Kind: ui.EventPatchesResolving, Text: "  - <info>Resolving patches from root package.</info>"})
	return addDefinitions(out, c, defs, func(string) string { return "root" })
}

// resolvePatchesFile is the PatchesFile resolver: the "patches" key of the patches-file setting's file.
func resolvePatchesFile(out Output, config Config, sources Sources, c *Collection) error {
	path := config.PatchesFile
	if path == "" {
		return nil
	}
	full := path
	if !filepath.IsAbs(path) {
		full = filepath.Join(sources.Dir, path)
	}
	// Like the plugin, a missing patches file is skipped.
	if !fsutil.Exists(full) {
		return nil
	}
	data, err := os.ReadFile(full) // #nosec G304 -- the project's own patches file.
	if err != nil {
		return err
	}
	emit(out, ui.Event{Kind: ui.EventPatchesResolving, Text: "  - <info>Resolving patches from patches file.</info>"})
	decoded, err := phpjson.Decode(data, true)
	if err != nil {
		return err
	}
	file, _ := decoded.(*phpjson.Array)
	if file == nil || !file.Has("patches") {
		return errors.New("No patches found.")
	}
	defs, _ := phpjson.Path(file, "patches").(*phpjson.Array)
	if defs == nil {
		return nil
	}
	return addDefinitions(out, c, defs, func(string) string { return "patches-file:" + path })
}

// resolveDependencies is the Dependencies resolver: extra.patches of each package composer.lock's
// "packages" lists. Like the plugin, it names the patched package, not the one defining the patch.
func resolveDependencies(out Output, config Config, sources Sources, c *Collection) error {
	lockData, err := sources.LockData()
	if err != nil {
		return err
	}
	if lockData == nil || !lockData.Isset("packages") {
		out.WriteAt(ui.Normal, "  - <info>Composer lock file does not exist.</info>")
		out.WriteAt(ui.Normal, "  - <info>Patches defined in dependencies will not be resolved.</info>")
		return nil
	}
	emit(out, ui.Event{Kind: ui.EventPatchesResolving, Text: "  - <info>Resolving patches from dependencies.</info>"})
	locked, _ := phpjson.Path(lockData, "packages").(*phpjson.Array)
	if locked == nil {
		return nil
	}
	for _, value := range locked.Values() {
		pkg, _ := value.(*phpjson.Array)
		if pkg == nil || slices.Contains(config.IgnoreDependencyPatches, phpjson.ToString(phpjson.Path(pkg, "name"))) {
			continue
		}
		defs, _ := phpjson.Path(pkg, "extra", "patches").(*phpjson.Array)
		if defs == nil {
			continue
		}
		if err := addDefinitions(out, c, defs, func(patched string) string { return "dependency:" + patched }); err != nil {
			return err
		}
	}
	return nil
}

// addDefinitions is findPatchesInJson followed by addPatch, with each patch's provenance.
func addDefinitions(out Output, c *Collection, defs *phpjson.Array, provenance func(patched string) string) error {
	for _, key := range defs.Keys() {
		name := key.String()
		value, _ := defs.Get(key)
		list, _ := value.(*phpjson.Array)
		if list == nil {
			continue
		}
		patches, err := definitions(out, name, list)
		if err != nil {
			return err
		}
		for _, p := range patches {
			p.Extra.SetString("provenance", provenance(name))
			c.Add(p)
		}
	}
	return nil
}

// definitions reads one package's patches in the expanded format, a list of objects, or the compact one,
// descriptions mapped to URLs.
func definitions(out Output, name string, list *phpjson.Array) ([]*Patch, error) {
	var patches []*Patch
	if first, _ := list.Get(phpjson.IntKey(0)); isArray(first) {
		out.WriteAt(ui.Verbose, "    Using expanded definition format for package <info>"+name+"</info>")
		for _, value := range list.Values() {
			def, _ := value.(*phpjson.Array)
			if def == nil {
				return nil, errors.New("A patch definition for " + name + " is not an object.")
			}
			url, _ := def.GetString("url")
			description, _ := def.GetString("description")
			if url == nil || description == nil {
				return nil, errors.New("A patch definition for " + name + " needs a url and a description.")
			}
			p := &Patch{Package: name, URL: phpjson.ToString(url), Description: phpjson.ToString(description), Extra: phpjson.NewArray()}
			if sum, _ := def.GetString("sha256"); sum != nil {
				p.SHA256 = phpjson.ToString(sum)
			}
			if depth, _ := def.GetString("depth"); depth != nil {
				d := phpjson.ToInt(depth)
				p.Depth = &d
			}
			if extra, ok := phpjson.Path(def, "extra").(*phpjson.Array); ok {
				p.Extra = extra.DeepClone()
			}
			patches = append(patches, p)
		}
		return patches, nil
	}
	out.WriteAt(ui.Verbose, "    Using compact definition format for package <info>"+name+"</info>")
	for _, key := range list.Keys() {
		url, _ := list.Get(key)
		patches = append(patches, &Patch{Package: name, URL: phpjson.ToString(url), Description: key.String(), Extra: phpjson.NewArray()})
	}
	return patches, nil
}

func isArray(v any) bool {
	_, ok := v.(*phpjson.Array)
	return ok
}
