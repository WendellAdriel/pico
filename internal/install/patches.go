package install

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/store"
)

// Patcher applies the project's patches to a package's files as they are placed.
type Patcher interface {
	// Digest identifies the patches a package gets, "" when it gets none.
	Digest(name string) string
	// Apply patches the package's files in dir.
	Apply(name, dir string) error
}

// patchState records, for each package whose files carry patches, the digest of those patches. It lives
// in vendor/.pico, so a package whose patches changed is placed and patched again.
type patchState struct {
	path    string
	digests map[string]string
	changed bool
}

func loadPatchState(vendorDir string) (*patchState, error) {
	s := &patchState{path: filepath.Join(vendorDir, PicoDir, "patches.json"), digests: map[string]string{}}
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	// A damaged record only means every patched package is patched again.
	_ = json.Unmarshal(data, &s.digests)
	return s, nil
}

func (s *patchState) set(name, digest string) {
	if s.digests[name] == digest {
		return
	}
	if digest == "" {
		delete(s.digests, name)
	} else {
		s.digests[name] = digest
	}
	s.changed = true
}

func (s *patchState) save() error {
	if !s.changed {
		return nil
	}
	if len(s.digests) == 0 {
		if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.MarshalIndent(s.digests, "", "    ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o777); err != nil {
		return err
	}
	return fsutil.SafeFilePutContents(s.path, append(data, '\n'), 0o666)
}

// patchDigest is the digest of the patches pkg gets, "" when the project patches nothing or not pkg.
func (m *Manager) patchDigest(pkg packages.Interface) string {
	if m.Patches == nil {
		return ""
	}
	return m.Patches.Digest(pkg.Name())
}

// carriesPatches reports whether pkg's installed files carry patches Pico applied.
func (m *Manager) carriesPatches(pkg packages.Interface) bool {
	return m.patches != nil && m.patches.digests[pkg.Name()] != ""
}

// patch applies pkg's patches to its files in dir, before they are moved into place.
func (m *Manager) patch(pkg packages.Interface, dir string) error {
	if m.patchDigest(pkg) == "" {
		return nil
	}
	return m.Patches.Apply(pkg.Name(), dir)
}

// modeFor is the materialization mode for pkg. Patched files are always private copies, so a patch never
// reaches the store or another project that links the same files. So are plugins, which often write into
// their own folder as they run, such as phpstan/extension-installer's GeneratedConfig.php.
func (m *Manager) modeFor(pkg packages.Interface) store.Mode {
	mode := m.mode()
	if mode == store.Hardlink && (m.patchDigest(pkg) != "" || isPluginPackage(pkg)) {
		return store.CloneOrCopy()
	}
	return mode
}

// recordPatches notes the patches an operation left on its package's files.
func (m *Manager) recordPatches(operation resolve.Operation) {
	if m.patches == nil {
		return
	}
	switch op := operation.(type) {
	case resolve.InstallOperation:
		m.patches.set(op.Package.Name(), m.placedDigest(op.Package))
	case resolve.UpdateOperation:
		m.patches.set(op.Target.Name(), m.placedDigest(op.Target))
	case resolve.UninstallOperation:
		m.patches.set(op.Package.Name(), "")
	}
}

// placedDigest is the digest of the patches on pkg's files once placed. Path packages are never patched.
func (m *Manager) placedDigest(pkg packages.Interface) string {
	if kindOf(pkg) == "path" || pkg.Data().PackageType() == "metapackage" {
		return ""
	}
	return m.patchDigest(pkg)
}

// repatch places again, from the store or a fresh clone, each installed package that operations left alone
// but whose patches changed since its files were patched, then patches it.
func (m *Manager) repatch(local resolve.LocalRepository, operations []resolve.Operation, devMode bool) error {
	if m.KeepPatches || (m.Patches == nil && len(m.patches.digests) == 0) {
		return nil
	}
	touched := map[string]bool{}
	for _, operation := range operations {
		if pkg, _ := targetOf(operation); pkg != nil {
			touched[pkg.Name()] = true
		}
	}
	installed, err := local.Packages()
	if err != nil {
		return err
	}
	for _, pkg := range installed {
		if _, alias := pkg.(*packages.Alias); alias || touched[pkg.Name()] {
			continue
		}
		digest := m.placedDigest(pkg)
		if m.patches.digests[pkg.Name()] == digest {
			continue
		}
		if kindOf(pkg) == "path" || pkg.Data().PackageType() == "metapackage" {
			m.patches.set(pkg.Name(), "")
			continue
		}
		if err := m.fetch(m.context(), pkg); err != nil {
			return err
		}
		if digest == "" {
			m.IO.WriteError("  - Removing the patches of <info>" + pkg.PrettyName() + "</info>")
		}
		path, _ := m.InstallPath(pkg)
		if err := m.installCode(pkg, path, false); err != nil {
			return err
		}
		if err := m.write(local, devMode); err != nil {
			return err
		}
		m.patches.set(pkg.Name(), digest)
	}
	return nil
}
