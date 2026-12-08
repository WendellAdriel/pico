package install

import (
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// Integrity is a pico.lock integrity value with the version and dist reference it was recorded for.
type Integrity struct {
	Version, Reference, Value string
}

// integrityOf is the integrity value to check pkg's dist against, "" when the lock records none for
// this version, such as during an update to another one.
func (m *Manager) integrityOf(pkg packages.Interface) string {
	i, ok := m.Integrity[pkg.Name()]
	if !ok || i.Version != pkg.PrettyVersion() || i.Reference != phpjson.Deref(pkg.Data().DistReference) {
		return ""
	}
	return i.Value
}
