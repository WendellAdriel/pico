package classmap

import (
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
)

// duplicatesFilter is ClassMap::DEFAULT_DUPLICATES_FILTER: paths whose duplicates are not worth a warning.
// The cases are spelled out because Go's (?i) also folds "ſ" and the Kelvin sign, which PCRE does not.
var duplicatesFilter = lazyregexp.New(`(?:^|/)([Tt][Ee][Ss][Tt]|[Ff][Ii][Xx][Tt][Uu][Rr][Ee]|[Ee][Xx][Aa][Mm][Pp][Ll][Ee]|[Ss][Tt][Uu][Bb])[Ss]?/`)

// rootPrefix matches a scheme or drive prefix such as "phar://", "vfs://c:" or "c:".
var rootPrefix = lazyregexp.New(`^(?:[0-9A-Za-z]{2,}:(?://(?:[A-Za-z]:)?)?|[A-Za-z]:)`)

// ClassMap is class-map-generator's ClassMap: classes and the files declaring them, in the order found,
// with the duplicates and PSR violations the scan ran into.
type ClassMap struct {
	classes   []string
	paths     map[string]string
	ambiguous ordered[[]string]
	// violations are the PSR warnings per file, keyed by its path with forward slashes.
	violations ordered[[]string]
	// replayed holds what a reused dump recorded, in place of the classes it did not scan again.
	replayed *Result
}

// NewClassMap returns an empty class map.
func NewClassMap() *ClassMap { return &ClassMap{paths: map[string]string{}} }

// Classes lists the class names in map order.
func (m *ClassMap) Classes() []string { return slices.Clone(m.classes) }

// Path is getClassPath: the file a class was first found in.
func (m *ClassMap) Path(class string) (string, bool) {
	path, ok := m.paths[class]
	return path, ok
}

// AddClass records where a class lives, replacing an earlier path, and drops the file's PSR violations.
func (m *ClassMap) AddClass(class, path string) {
	m.violations.remove(strings.ReplaceAll(path, `\`, "/"))
	if _, ok := m.paths[class]; !ok {
		m.classes = append(m.classes, class)
	}
	m.paths[class] = path
}

func (m *ClassMap) addAmbiguousClass(class, path string) {
	paths, _ := m.ambiguous.get(class)
	m.ambiguous.set(class, append(paths, path))
}

func (m *ClassMap) addPsrViolation(warning, path string) {
	key := strings.TrimRight(strings.ReplaceAll(path, `\`, "/"), "/")
	warnings, _ := m.violations.get(key)
	m.violations.set(key, append(warnings, warning))
}

// PsrViolations lists the PSR warnings, grouped by file in the order the files were scanned.
func (m *ClassMap) PsrViolations() []string {
	var warnings []string
	for _, key := range m.violations.keys {
		warnings = append(warnings, m.violations.values[key]...)
	}
	return warnings
}

// ClearPsrViolationsByPath drops the warnings for files at or under prefix.
func (m *ClassMap) ClearPsrViolationsByPath(prefix string) {
	prefix = strings.TrimRight(strings.ReplaceAll(prefix, `\`, "/"), "/")
	for _, path := range slices.Clone(m.violations.keys) {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			m.violations.remove(path)
		}
	}
}

// AmbiguousClass is a class found in more than one file: the files after the one the map uses.
type AmbiguousClass struct {
	Class string
	Paths []string
}

// AmbiguousClasses is getAmbiguousClasses. With filter, it skips duplicates in test, fixture, example and
// stub folders, and classes left with none.
func (m *ClassMap) AmbiguousClasses(filter bool) []AmbiguousClass {
	var result []AmbiguousClass
	for _, class := range m.ambiguous.keys {
		paths := m.ambiguous.values[class]
		if filter {
			paths = slices.DeleteFunc(slices.Clone(paths), func(path string) bool {
				return duplicatesFilter.MatchString(strings.ReplaceAll(path, `\`, "/"))
			})
		}
		if len(paths) > 0 {
			result = append(result, AmbiguousClass{class, paths})
		}
	}
	return result
}

// AmbiguousFolders is getAmbiguousFolders: groups of folder or file names that differ only in letter case,
// which merge into one on case-insensitive filesystems. With filter, groups seen only in test, fixture,
// example and stub folders are left out.
func (m *ClassMap) AmbiguousFolders(filter bool) [][]string {
	var paths []string
	for _, class := range m.classes {
		paths = append(paths, strings.ReplaceAll(m.paths[class], `\`, "/"))
	}
	for _, class := range m.ambiguous.keys {
		for _, path := range m.ambiguous.values[class] {
			paths = append(paths, strings.ReplaceAll(path, `\`, "/"))
		}
	}
	slices.Sort(paths)

	first := map[string]string{}
	var variants ordered[*ordered[string]]
	previous := ""
	for _, path := range paths {
		common := commonPrefixLength(path, previous)
		skipUntil := 0
		if common > 0 {
			skipUntil = max(strings.LastIndexByte(path[:common], '/'), 0)
		}
		previous = path
		folded := foldCase(path)
		rootLength := len(rootPrefix.FindString(path))
		offset := 0
		for name := range strings.SplitSeq(path, "/") {
			end := offset + len(name)
			if name != "" && end > rootLength && end > skipUntil {
				prefix := folded[:end]
				if firstPath, ok := first[prefix]; !ok {
					first[prefix] = path[:end]
				} else if firstPath[offset:] != name {
					names, ok := variants.get(prefix)
					if !ok {
						names = &ordered[string]{}
						variants.set(prefix, names)
					}
					if _, seen := names.get(name); !seen {
						names.set(name, path[:end])
					}
				}
			}
			offset = end + 1
		}
	}
	if len(variants.keys) == 0 {
		return nil
	}

	var relevant map[string]bool
	if filter {
		relevant = map[string]bool{}
		for _, path := range paths {
			if duplicatesFilter.MatchString(path) {
				continue
			}
			folded := foldCase(path)
			for i := range len(folded) {
				if folded[i] == '/' {
					relevant[folded[:i]] = true
				}
			}
			relevant[folded] = true
		}
	}
	prefixes := slices.Clone(variants.keys)
	slices.Sort(prefixes)
	var result [][]string
	for _, prefix := range prefixes {
		if relevant != nil && !relevant[prefix] {
			continue
		}
		names := variants.values[prefix]
		group := []string{first[prefix]}
		for _, name := range names.keys {
			group = append(group, names.values[name])
		}
		result = append(result, group)
	}
	return result
}

// Sort is ksort on the class names.
func (m *ClassMap) Sort() { slices.Sort(m.classes) }

func commonPrefixLength(a, b string) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}

func foldCase(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// ordered is a PHP array with string keys: values in insertion order.
type ordered[V any] struct {
	keys   []string
	values map[string]V
}

func (o *ordered[V]) get(key string) (V, bool) {
	value, ok := o.values[key]
	return value, ok
}

func (o *ordered[V]) set(key string, value V) {
	if o.values == nil {
		o.values = map[string]V{}
	}
	if _, ok := o.values[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
}

func (o *ordered[V]) remove(key string) {
	if _, ok := o.values[key]; !ok {
		return
	}
	delete(o.values, key)
	o.keys = slices.DeleteFunc(o.keys, func(k string) bool { return k == key })
}

// Replayed is the class map a reused dump returns: its PSR warnings, class count and ambiguity.
func Replayed(result *Result) *ClassMap {
	m := NewClassMap()
	for _, warning := range result.Violations {
		m.addPsrViolation(warning, "")
	}
	m.replayed = result
	return m
}

// Count is the number of classes, as count($classMap) is.
func (m *ClassMap) Count() int {
	if m.replayed != nil {
		return m.replayed.Classes
	}
	return len(m.classes)
}

// HasAmbiguities reports duplicate classes or path casings. filter leaves out those in test, fixture,
// example and stub folders. A reused dump answers for the filter its dump used.
func (m *ClassMap) HasAmbiguities(filter bool) bool {
	if m.replayed != nil {
		return m.replayed.Ambiguous
	}
	return len(m.AmbiguousClasses(filter)) > 0 || len(m.AmbiguousFolders(filter)) > 0
}
