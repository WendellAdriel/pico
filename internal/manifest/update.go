package manifest

import (
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/WendellAdriel/pico/internal/manifestname"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/yamlfile"
)

// Update carries a command's composer.json change into pico.yaml, keeping the text and comments of unchanged
// entries. When the merge does not convert back to composer.json, it returns a fresh conversion instead.
func Update(picoYAML, composerJSON []byte) ([]byte, error) {
	fresh, err := ToYAML(composerJSON)
	if err != nil {
		return nil, err
	}
	merged, ok := Merge(picoYAML, fresh)
	if !ok {
		return fresh, nil
	}
	back, err := ToJSON(merged)
	if err != nil || sameManifest(composerJSON, back) != nil {
		return fresh, nil //nolint:nilerr // A merge that does not convert back gives way to the fresh file.
	}
	return merged, nil
}

// text is a YAML file split into lines, each with its newline.
type text []string

// Merge carries fresh's entries into original, keeping original's text and comments where an entry is
// unchanged. It reports false when either file is not a YAML mapping.
func Merge(original, fresh []byte) ([]byte, bool) {
	origRoot, err := yamlfile.Parse(manifestname.DefaultYAML, original)
	if err != nil || origRoot == nil || origRoot.Kind != yaml.MappingNode {
		return nil, false
	}
	freshRoot, err := yamlfile.Parse(manifestname.DefaultYAML, fresh)
	if err != nil || freshRoot == nil {
		return nil, false
	}
	a, b := lines(original), lines(fresh)
	out, ok := mergeMapping(a, origRoot, span{0, len(a)}, b, freshRoot, span{0, len(b)}, nil)
	if !ok {
		return nil, false
	}
	return []byte(strings.Join(out, "")), true
}

func lines(data []byte) text {
	s := string(data)
	if s != "" && !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	t := strings.SplitAfter(s, "\n")
	return t[:len(t)-1]
}

// span is a range of lines [from, to).
type span struct{ from, to int }

// entry is one key of a block mapping: its comment lines and key line start at start, its value runs to
// end, and the blank lines after it are part of it.
type entry struct {
	key, value *yaml.Node
	start, end int
}

// entries splits a block mapping's lines into its keys. Comment lines right above a key belong to it.
func entries(t text, m *yaml.Node, within span) (prefix span, list []entry) {
	for i := 0; i < len(m.Content); i += 2 {
		start := m.Content[i].Line - 1
		for start-1 >= within.from && strings.HasPrefix(strings.TrimSpace(t[start-1]), "#") {
			start--
		}
		list = append(list, entry{key: m.Content[i], value: m.Content[i+1], start: start})
	}
	for i := range list {
		list[i].end = within.to
		if i+1 < len(list) {
			list[i].end = list[i+1].start
		}
	}
	prefix = within
	if len(list) > 0 {
		prefix.to = list[0].start
	}
	return prefix, list
}

// mergeMapping writes the merged lines of a block mapping. At the top level the original key order is
// kept; below it the fresh order is, since Composer's content hash depends on the order inside require.
func mergeMapping(a text, origMap *yaml.Node, origSpan span, b text, freshMap *yaml.Node, freshSpan span, path []string) ([]string, bool) {
	if origMap.Style&yaml.FlowStyle != 0 || freshMap.Style&yaml.FlowStyle != 0 {
		return nil, false
	}
	tail := trailingBlanks(a[origSpan.from:origSpan.to])
	origSpan.to -= len(tail)
	freshSpan.to -= len(trailingBlanks(b[freshSpan.from:freshSpan.to]))
	prefix, origEntries := entries(a, origMap, origSpan)
	_, freshEntries := entries(b, freshMap, freshSpan)
	origIndex := map[string]int{}
	for i, e := range origEntries {
		origIndex[e.key.Value] = i
	}
	freshIndex := map[string]int{}
	for i, e := range freshEntries {
		freshIndex[e.key.Value] = i
	}
	order := mergedOrder(origEntries, freshEntries, path == nil)
	out := slices.Clone(a[prefix.from:prefix.to])
	for _, key := range order {
		f := freshEntries[freshIndex[key]]
		i, kept := origIndex[key]
		if !kept {
			moved, ok := reindent(b[f.start:f.end], f.key.Column-1, newColumn(origEntries, f))
			if !ok {
				return nil, false
			}
			out = append(out, moved...)
			continue
		}
		o := origEntries[i]
		switch {
		case sameEntry(path, a[o.start:o.end], o, b[f.start:f.end], f):
			out = append(out, a[o.start:o.end]...)
		case o.value.Kind == yaml.MappingNode && f.value.Kind == yaml.MappingNode && len(o.value.Content) > 0 && len(f.value.Content) > 0 && o.value.Line > o.key.Line:
			head := a[o.start:o.key.Line]
			children, ok := mergeMapping(a, o.value, span{o.key.Line, o.end}, b, f.value, span{f.key.Line, f.end}, append(slices.Clone(path), key))
			if !ok {
				return nil, false
			}
			out = append(append(out, head...), children...)
		default:
			value := b[f.key.Line-1 : f.end]
			moved, ok := reindent(value[:len(value)-len(trailingBlanks(value))], f.key.Column-1, o.key.Column-1)
			if !ok {
				return nil, false
			}
			out = append(append(out, a[o.start:o.key.Line-1]...), moved...)
			out = append(out, trailingBlanks(a[o.start:o.end])...)
		}
	}
	return append(out, tail...), true
}

// mergedOrder is the keys of the merged mapping: at the top level the original order, with each new key
// after the key it follows in the fresh file; below it the fresh order.
func mergedOrder(orig, fresh []entry, top bool) []string {
	var order []string
	if !top {
		for _, f := range fresh {
			order = append(order, f.key.Value)
		}
		return order
	}
	inFresh := map[string]bool{}
	for _, f := range fresh {
		inFresh[f.key.Value] = true
	}
	for _, o := range orig {
		if inFresh[o.key.Value] {
			order = append(order, o.key.Value)
		}
	}
	for i, f := range fresh {
		if slices.Contains(order, f.key.Value) {
			continue
		}
		at := 0
		for j := i - 1; j >= 0; j-- {
			if k := slices.Index(order, fresh[j].key.Value); k >= 0 {
				at = k + 1
				break
			}
		}
		order = slices.Insert(order, at, f.key.Value)
	}
	return order
}

// sameEntry converts each entry inside its parent keys, so php: 8.2 and php: "8.2" match. Entries that
// do not convert alone are compared as YAML data.
func sameEntry(path []string, origLines []string, o entry, freshLines []string, f entry) bool {
	a, errA := ToJSON(alone(path, origLines, o))
	b, errB := ToJSON(alone(path, freshLines, f))
	if errA == nil && errB == nil {
		va, _ := phpjson.Parse(a)
		vb, _ := phpjson.Parse(b)
		return SameData(va, vb) && sameOrder(va, vb)
	}
	ov, err1 := fromNode(o.value)
	fv, err2 := fromNode(f.value)
	return err1 == nil && err2 == nil && SameData(ov, fv) && sameOrder(ov, fv)
}

// alone is an entry as a file of its own, under its parent keys.
func alone(path []string, lines []string, e entry) []byte {
	var b strings.Builder
	for depth, key := range path {
		b.WriteString(strings.Repeat("  ", depth))
		yamlfile.WriteScalar(&b, key, false)
		b.WriteString(":\n")
	}
	moved, _ := reindent(lines, e.key.Column-1, 2*len(path))
	b.WriteString(strings.Join(moved, ""))
	return []byte(b.String())
}

// sameOrder compares the key order of two objects at every level.
func sameOrder(a, b phpjson.Value) bool {
	if !slices.Equal(a.Keys, b.Keys) {
		return false
	}
	for i := range a.Values {
		if a.Values[i].Kind == '{' && !sameOrder(a.Values[i], b.Values[i]) {
			return false
		}
	}
	return true
}

// newColumn is the column a new key takes: that of the mapping's other keys, or its fresh one in a
// mapping that had none.
func newColumn(orig []entry, f entry) int {
	if len(orig) > 0 {
		return orig[0].key.Column - 1
	}
	return f.key.Column - 1
}

// reindent moves lines from one key column to another.
func reindent(lines []string, from, to int) ([]string, bool) {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			out = append(out, line)
			continue
		}
		switch {
		case to > from:
			line = strings.Repeat(" ", to-from) + line
		case to < from:
			if !strings.HasPrefix(line, strings.Repeat(" ", from-to)) {
				return nil, false
			}
			line = line[from-to:]
		}
		out = append(out, line)
	}
	return out, true
}

func trailingBlanks(lines []string) []string {
	i := len(lines)
	for i > 0 && strings.TrimSpace(lines[i-1]) == "" {
		i--
	}
	return lines[i:]
}
