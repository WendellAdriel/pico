package resolve

import "github.com/WendellAdriel/pico/internal/packages"

// orderedMap is a PHP array with string keys: setting an existing key keeps its position, and a key set
// again after a delete moves to the end.
type orderedMap[V any] struct {
	keys    []string
	entries map[string]orderedEntry[V]
	live    int
}

// orderedEntry is a key's value and its place in keys.
type orderedEntry[V any] struct {
	pos   int
	value V
}

func (m *orderedMap[V]) set(key string, value V) {
	if m.entries == nil {
		m.entries = map[string]orderedEntry[V]{}
	}
	entry, ok := m.entries[key]
	if !ok {
		entry.pos = len(m.keys)
		m.keys = append(m.keys, key)
		m.live++
	}
	entry.value = value
	m.entries[key] = entry
}

func (m *orderedMap[V]) get(key string) (V, bool) {
	entry, ok := m.entries[key]
	return entry.value, ok
}

func (m *orderedMap[V]) has(key string) bool {
	_, ok := m.entries[key]
	return ok
}

func (m *orderedMap[V]) delete(key string) {
	entry, ok := m.entries[key]
	if !ok {
		return
	}
	m.keys[entry.pos] = ""
	delete(m.entries, key)
	m.live--
	if m.live*2 < len(m.keys) {
		m.compact()
	}
}

func (m *orderedMap[V]) compact() {
	keys := m.keyList()
	for i, key := range keys {
		entry := m.entries[key]
		entry.pos = i
		m.entries[key] = entry
	}
	m.keys = keys
}

func (m *orderedMap[V]) len() int { return m.live }

// keyList returns the keys in order; changing the map afterwards leaves the list as it was, as PHP's
// foreach iterates a copy.
func (m *orderedMap[V]) keyList() []string {
	keys := make([]string, 0, m.live)
	for i, key := range m.keys {
		if entry, ok := m.entries[key]; ok && entry.pos == i {
			keys = append(keys, key)
		}
	}
	return keys
}

// packageSet is a PHP array of packages keyed by spl_object_id: insertion order, no duplicates.
type packageSet struct {
	list  []packages.Interface
	index map[packages.Interface]bool
}

func (s *packageSet) add(pkg packages.Interface) {
	if s.index == nil {
		s.index = map[packages.Interface]bool{}
	}
	if !s.index[pkg] {
		s.index[pkg] = true
		s.list = append(s.list, pkg)
	}
}

func (s *packageSet) has(pkg packages.Interface) bool { return s.index[pkg] }

func (s *packageSet) remove(pkg packages.Interface) {
	if !s.index[pkg] {
		return
	}
	delete(s.index, pkg)
	for i, existing := range s.list {
		if existing == pkg {
			s.list = append(s.list[:i:i], s.list[i+1:]...)
			return
		}
	}
}

// versionMap maps normalized versions to pretty versions in insertion order.
type versionMap = orderedMap[string]
