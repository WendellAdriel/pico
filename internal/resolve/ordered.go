package resolve

import "github.com/WendellAdriel/pico/internal/packages"

// orderedMap is a PHP array with string keys: setting an existing key keeps its position, and a key set
// again after a delete moves to the end.
type orderedMap[V any] struct {
	keys   []string
	values map[string]V
	pos    map[string]int
	live   int
}

func (m *orderedMap[V]) init() {
	if m.values == nil {
		m.values = map[string]V{}
		m.pos = map[string]int{}
	}
}

func (m *orderedMap[V]) set(key string, value V) {
	m.init()
	if _, ok := m.values[key]; !ok {
		m.pos[key] = len(m.keys)
		m.keys = append(m.keys, key)
		m.live++
	}
	m.values[key] = value
}

func (m *orderedMap[V]) get(key string) (V, bool) {
	v, ok := m.values[key]
	return v, ok
}

func (m *orderedMap[V]) has(key string) bool {
	_, ok := m.values[key]
	return ok
}

func (m *orderedMap[V]) delete(key string) {
	if _, ok := m.values[key]; !ok {
		return
	}
	m.keys[m.pos[key]] = ""
	delete(m.values, key)
	delete(m.pos, key)
	m.live--
	if m.live*2 < len(m.keys) {
		m.compact()
	}
}

func (m *orderedMap[V]) compact() {
	keys := m.keyList()
	for i, key := range keys {
		m.pos[key] = i
	}
	m.keys = keys
}

func (m *orderedMap[V]) len() int { return m.live }

// keyList returns the keys in order; changing the map afterwards leaves the list as it was, as PHP's
// foreach iterates a copy.
func (m *orderedMap[V]) keyList() []string {
	keys := make([]string, 0, m.live)
	for i, key := range m.keys {
		if p, ok := m.pos[key]; ok && p == i {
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
