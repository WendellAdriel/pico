package script

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

// mayAutoload reports whether the root package's autoload rules, as Composer's doRun registers them with
// createLoader (autoload only: its generator has no dev mode), could load class, a name without a namespace.
// It errs toward yes: a yes only costs asking the PHP host, while a no skips a class Composer would find.
// Scripts such as "phpunit" then never start PHP.
func (d *Dispatcher) mayAutoload(class string) bool {
	rules, ok := d.Autoload.(*phpjson.Array)
	if !ok {
		return false
	}
	if psr0, ok := rules.Value("psr-0").(*phpjson.Array); ok {
		path := strings.ReplaceAll(class, "_", "/") + ".php"
		for key, dirs := range psr0.All() {
			if strings.HasPrefix(class, strings.TrimLeft(key.String(), `\`)) && anyFileExists(d.Dir, dirs, path) {
				return true
			}
		}
	}
	if psr4, ok := rules.Value("psr-4").(*phpjson.Array); ok {
		for key, dirs := range psr4.All() {
			// Only the fallback, "" or "\" as Composer trims it, can hold a class without a namespace.
			if strings.TrimLeft(key.String(), `\`) == "" && anyFileExists(d.Dir, dirs, class+".php") {
				return true
			}
		}
	}
	if d.classmapClasses == nil {
		d.classmapClasses = classmapDeclarations(d.Dir, stringValues(rules.Value("classmap")))
	}
	return d.classmapClasses[strings.ToLower(class)]
}

// rootPath is an autoload path of the root package: Composer keeps an absolute one as written and reads a
// relative one from the project folder.
func rootPath(dir, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(dir, path)
}

func anyFileExists(dir string, dirs any, path string) bool {
	for _, base := range stringValues(dirs) {
		if _, err := os.Stat(filepath.Join(rootPath(dir, base), path)); err == nil {
			return true
		}
	}
	return false
}

// declaration finds the names a PHP file declares, without their namespace. A name in a comment or a
// string counts too, which only errs toward yes.
var declaration = lazyregexp.New(`(?i)\b(?:class|interface|trait|enum)\s+([A-Za-z_\x{80}-\x{10FFFF}][A-Za-z0-9_\x{80}-\x{10FFFF}]*)`)

// classmapDeclarations is every name the classmap's files declare, lowercased as PHP compares class names.
// A listed file counts whatever its extension; a folder's .php, .inc and .hh files count, through symlinked
// folders too, as Composer's ClassMapGenerator follows links.
func classmapDeclarations(dir string, paths []string) map[string]bool {
	names := map[string]bool{}
	read := func(file string) {
		content, err := os.ReadFile(file) // #nosec G304 -- the root package's own classmap.
		if err != nil {
			return
		}
		for _, match := range declaration.FindAllSubmatch(content, -1) {
			names[strings.ToLower(string(match[1]))] = true
		}
	}
	visited := map[string]bool{}
	var walk func(folder string)
	walk = func(folder string) {
		real, err := filepath.EvalSymlinks(folder)
		if err != nil || visited[real] {
			return
		}
		visited[real] = true
		entries, err := os.ReadDir(folder)
		if err != nil {
			return
		}
		for _, entry := range entries {
			path := filepath.Join(folder, entry.Name())
			info, err := os.Stat(path)
			if err != nil {
				continue
			}
			if info.IsDir() {
				walk(path)
				continue
			}
			switch strings.ToLower(filepath.Ext(path)) {
			case ".php", ".inc", ".hh":
				read(path)
			}
		}
	}
	for _, path := range paths {
		roots := []string{rootPath(dir, path)}
		if strings.Contains(path, "*") {
			roots, _ = filepath.Glob(roots[0])
		}
		for _, root := range roots {
			info, err := os.Stat(root)
			switch {
			case err != nil:
			case info.IsDir():
				walk(root)
			default:
				read(root)
			}
		}
	}
	return names
}

// stringValues reads an autoload value that is one path or a list of them.
func stringValues(value any) []string {
	switch value := value.(type) {
	case string:
		return []string{value}
	case *phpjson.Array:
		var out []string
		for _, item := range value.Values() {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}
