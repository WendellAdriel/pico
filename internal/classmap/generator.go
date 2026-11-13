package classmap

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/WendellAdriel/pico/internal/fsutil"
)

// vcsDirectories are the folders Symfony Finder skips by default.
var vcsDirectories = []string{".svn", "_svn", "CVS", "_darcs", ".arch-params", ".monotone", ".bzr", ".git", ".hg"}

// streamWrapper matches the PHP stream wrapper prefixes a CLI build registers.
var streamWrapper = regexp.MustCompile(`^(?:https|ftps|compress\.zlib|php|file|glob|data|http|ftp|phar|zip)://`)

// Generator is class-map-generator's ClassMapGenerator with avoidDuplicateScans on: it scans files and
// folders for classes, and skips a file it already took classes from.
type Generator struct {
	extensions []string
	cwd        string
	scanned    map[string]bool
	// Map collects the classes found so far.
	Map *ClassMap
	// Cache, when set, holds the classes of files scanned before, by content hash.
	Cache *Cache
}

// NewGenerator scans files with the given extensions. Relative paths resolve against cwd.
func NewGenerator(extensions []string, cwd string) *Generator {
	return &Generator{extensions: extensions, cwd: cwd, scanned: map[string]bool{}, Map: NewClassMap()}
}

// Scan types for ScanPaths.
const (
	TypeClassmap = "classmap"
	TypePsr0     = "psr-0"
	TypePsr4     = "psr-4"
)

// ScanPaths is scanPaths: it adds the classes in a file, or in the matching files under a folder or glob.
// For psr-0 and psr-4, only classes whose name fits the file's location under path are kept, and the rest
// become PSR violations. Files whose path matches excluded are skipped.
func (g *Generator) ScanPaths(path string, excluded *regexp.Regexp, autoloadType, namespace string) error {
	var found []foundFile
	switch {
	case fsutil.IsFile(path):
		found = []foundFile{{path: path}}
	case fsutil.IsDir(path) || strings.Contains(path, "*"):
		var err error
		if found, err = g.find(path); err != nil {
			return err
		}
	default:
		return fmt.Errorf("Could not scan for classes inside \"%s\" which does not appear to be a file nor a folder", path)
	}

	files, err := g.candidates(found, excluded)
	if err != nil {
		return err
	}
	g.parse(files)
	for _, file := range files {
		if file.skip || g.scanned[file.real] {
			continue
		}
		if file.err != nil {
			return file.err
		}
		classes := file.classes
		if autoloadType != TypeClassmap {
			classes = g.filterByNamespace(classes, file.path, namespace, autoloadType, path)
			if len(classes) > 0 {
				g.scanned[file.real] = true
			}
		} else {
			g.scanned[file.real] = true
		}
		for _, class := range classes {
			existing, ok := g.Map.Path(class)
			switch {
			case !ok:
				g.Map.AddClass(class, file.path)
			case existing != file.path:
				g.Map.addAmbiguousClass(class, file.path)
			}
		}
	}
	return nil
}

// candidate is a file ScanPaths may take classes from.
type candidate struct {
	path, real string
	// skip marks a file the exclusion pattern covers.
	skip    bool
	classes []string
	err     error
}

// candidates resolves the files' paths, as scanPaths does before parsing each one.
func (g *Generator) candidates(found []foundFile, excluded *regexp.Regexp) ([]candidate, error) {
	cwd := g.realCwd()
	var files []candidate
	for _, file := range found {
		if !slices.Contains(g.extensions, extension(file.path)) {
			continue
		}
		filePath := file.path
		isStream := streamWrapper.MatchString(filePath)
		if !isAbsolutePath(filePath) && !isStream {
			filePath = fsutil.NormalizePath(cwd + "/" + filePath)
		} else {
			filePath = collapseSlashes(filePath)
		}
		realPath := file.real
		switch {
		case isStream:
			realPath = filePath
		case realPath == "":
			resolved, ok := fsutil.Realpath(filePath)
			if !ok {
				return nil, fmt.Errorf("realpath of %s failed to resolve, got false", filePath)
			}
			realPath = resolved
		}
		skip := excluded != nil && (excluded.MatchString(filepath.ToSlash(realPath)) || excluded.MatchString(filepath.ToSlash(filePath)))
		files = append(files, candidate{path: filePath, real: realPath, skip: skip})
	}
	return files, nil
}

// parse finds the classes of the files not skipped or scanned before, in parallel.
func (g *Generator) parse(files []candidate) {
	work := make(chan int)
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), len(files)) {
		wg.Go(func() {
			for i := range work {
				files[i].classes, files[i].err = g.findClasses(files[i].path)
			}
		})
	}
	for i := range files {
		if !files[i].skip && !g.scanned[files[i].real] {
			work <- i
		}
	}
	close(work)
	wg.Wait()
}

func (g *Generator) findClasses(path string) ([]string, error) {
	if g.Cache == nil {
		return FindClasses(path)
	}
	return g.Cache.findClasses(path)
}

func (g *Generator) filterByNamespace(classes []string, filePath, baseNamespace, namespaceType, basePath string) []string {
	var valid, rejected []string
	realSubPath := ""
	if len(basePath)+1 < len(filePath) {
		realSubPath = filePath[len(basePath)+1:]
	}
	if dot := strings.LastIndexByte(realSubPath, '.'); dot >= 0 {
		realSubPath = realSubPath[:dot]
	}
	separator := string(filepath.Separator)
	for _, class := range classes {
		var subPath string
		if namespaceType == TypePsr0 {
			if baseNamespace != "" && !strings.HasPrefix(class, baseNamespace) {
				rejected = append(rejected, class)
				continue
			}
			if i := strings.LastIndexByte(class, '\\'); i >= 0 {
				subPath = strings.ReplaceAll(class[:i+1], `\`, separator) + strings.ReplaceAll(class[i+1:], "_", separator)
			} else {
				subPath = strings.ReplaceAll(class, "_", separator)
			}
		} else {
			subNamespace := class
			if baseNamespace != "" {
				subNamespace = class[min(len(baseNamespace), len(class)):]
			}
			subPath = strings.ReplaceAll(subNamespace, `\`, separator)
		}
		if subPath == realSubPath {
			valid = append(valid, class)
		} else {
			rejected = append(rejected, class)
		}
	}
	if len(valid) > 0 {
		return valid
	}
	cwd := fsutil.NormalizePath(g.realCwd())
	shortPath := shorten(fsutil.NormalizePath(filePath), cwd)
	shortBasePath := shorten(fsutil.NormalizePath(basePath), cwd)
	for _, class := range rejected {
		g.Map.addPsrViolation(fmt.Sprintf("Class %s located in %s does not comply with %s autoloading standard (rule: %s => %s). Skipping.",
			class, shortPath, namespaceType, baseNamespace, shortBasePath), filePath)
	}
	return nil
}

func shorten(path, cwd string) string {
	if rest, ok := strings.CutPrefix(path, cwd); ok {
		return "." + rest
	}
	return path
}

func (g *Generator) realCwd() string {
	if real, ok := fsutil.Realpath(g.cwd); ok {
		return real
	}
	return g.cwd
}

// foundFile is a file the finder listed, with its real path when the walk could derive it.
type foundFile struct{ path, real string }

// find lists what Symfony Finder yields for files()->followLinks()->name(extensions)->in(path): files in
// directory order, depth first, without VCS folders and dot files.
func (g *Generator) find(path string) ([]foundFile, error) {
	var roots []string
	if fsutil.IsDir(path) {
		roots = []string{normalizeDir(path)}
	} else {
		matches := fsutil.GlobDirs(path)
		if len(matches) == 0 {
			return nil, fmt.Errorf("The \"%s\" directory does not exist.", path)
		}
		slices.Sort(matches)
		for _, match := range matches {
			roots = append(roots, normalizeDir(match))
		}
	}
	var files []foundFile
	for _, root := range roots {
		base := root
		if base != "/" && !strings.HasSuffix(base, string(filepath.Separator)) && !strings.HasSuffix(base, "/") {
			base += string(filepath.Separator)
		}
		real, _ := fsutil.Realpath(root)
		if err := g.walk(base, "", real, &files); err != nil {
			return nil, err
		}
	}
	return files, nil
}

// walk lists the files under base+sub. real is that folder's real path, or "" when unknown; entries
// that are not symlinks extend it without a system call.
func (g *Generator) walk(base, sub, real string, files *[]foundFile) error {
	dir, err := os.Open(base + sub) // #nosec G304 -- a folder the autoload configuration names.
	if err != nil {
		return fmt.Errorf("RecursiveDirectoryIterator::__construct(%s): %s", base+sub, fsutil.DirectoryWarning(base+sub, err))
	}
	entries, err := dir.ReadDir(-1)
	_ = dir.Close()
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		mode := entry.Type()
		entryReal := ""
		if real != "" {
			entryReal = strings.TrimSuffix(real, string(filepath.Separator)) + string(filepath.Separator) + name
		}
		if mode&os.ModeSymlink != 0 {
			info, err := os.Stat(base + sub + name)
			if err != nil {
				continue
			}
			mode = info.Mode().Type()
			entryReal, _ = fsutil.Realpath(base + sub + name)
		}
		if mode.IsDir() {
			if slices.Contains(vcsDirectories, name) || isDotName(name) {
				continue
			}
			if err := g.walk(base, sub+name+string(filepath.Separator), entryReal, files); err != nil {
				return err
			}
			continue
		}
		if !mode.IsRegular() || isDotName(name) || !g.matchesExtension(name) {
			continue
		}
		*files = append(*files, foundFile{base + sub + name, entryReal})
	}
	return nil
}

func (g *Generator) matchesExtension(name string) bool {
	for _, ext := range g.extensions {
		if strings.HasSuffix(name, "."+ext) {
			return true
		}
	}
	return false
}

// isDotName reports a name Finder's ignoreDotFiles drops: a dot followed by at least one character.
func isDotName(name string) bool { return len(name) > 1 && name[0] == '.' }

// normalizeDir is Finder::normalizeDir: the folder without trailing separators.
func normalizeDir(dir string) string {
	if dir == "/" {
		return dir
	}
	return strings.TrimRightFunc(dir, func(r rune) bool { return r == '/' || r == filepath.Separator })
}

// extension is pathinfo's PATHINFO_EXTENSION.
func extension(path string) string {
	base := path[strings.LastIndexAny(path, `/`+string(filepath.Separator))+1:]
	if dot := strings.LastIndexByte(base, '.'); dot >= 0 {
		return base[dot+1:]
	}
	return ""
}

// isAbsolutePath is ClassMapGenerator::isAbsolutePath.
func isAbsolutePath(path string) bool {
	return strings.HasPrefix(path, "/") || len(path) > 1 && path[1] == ':' || strings.HasPrefix(path, `\\`)
}

// collapseSlashes is preg_replace('{(?<![:/])[\\/]{2,}}', '/'): runs of separators become one slash,
// unless the run follows a colon or a slash, as in "phar://".
func collapseSlashes(path string) string {
	var b strings.Builder
	for i := 0; i < len(path); {
		if isSlash(path[i]) && (i == 0 || path[i-1] != ':' && path[i-1] != '/') {
			j := i
			for j < len(path) && isSlash(path[j]) {
				j++
			}
			if j-i >= 2 {
				b.WriteByte('/')
				i = j
				continue
			}
		}
		b.WriteByte(path[i])
		i++
	}
	return b.String()
}

func isSlash(c byte) bool { return c == '/' || c == '\\' }
