package install

import (
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/resolve"
)

// PluginInstaller is the plugin side of PluginInstaller: Pico places the files, the host runs the plugin.
type PluginInstaller interface {
	// Prepare fails early for a plugin the user does not allow, as PluginInstaller::prepare does.
	Prepare(pkg packages.Interface) error
	// Activate registers a plugin package once it is installed.
	Activate(local resolve.LocalRepository, pkg packages.Interface) error
	// Deactivate deactivates the version an update replaces.
	Deactivate(pkg packages.Interface) error
	// Uninstall tells a plugin it is being removed.
	Uninstall(pkg packages.Interface) error
}

// CustomInstaller is an installer a plugin added, as InstallationManager::addInstaller registers it.
type CustomInstaller interface {
	// Handles reports whether a plugin's installer supports the package's type.
	Handles(pkg packages.Interface) (bool, error)
	// InstallPath is the installer's getInstallPath.
	InstallPath(pkg packages.Interface) (string, error)
	// Run runs an operation through the installer. Its file work calls back to steps.
	Run(local resolve.LocalRepository, operation resolve.Operation, steps CustomSteps) error
}

// CustomSteps are DownloadManager's file steps, which Pico performs for a plugin's installer.
type CustomSteps interface {
	Install(pkg packages.Interface, path string) error
	Update(initial, target packages.Interface, path string) error
	Remove(pkg packages.Interface, path string) error
	InstallBinaries(pkg packages.Interface, path string) error
	RemoveBinaries(pkg packages.Interface) error
}

// custom reports whether a plugin's installer handles pkg. PluginInstaller and MetapackageInstaller keep
// their types, so a plugin can only take over the types LibraryInstaller would install.
func (m *Manager) custom(pkg packages.Interface) (bool, error) {
	if m.Custom == nil || isPluginPackage(pkg) || pkg.Data().PackageType() == "metapackage" {
		return false, nil
	}
	return m.Custom.Handles(pkg)
}

// customOperation reports whether a plugin's installer runs an operation. An update whose initial
// package a plugin's installer placed goes through it too, as InstallationManager lets it remove that.
func (m *Manager) customOperation(operation resolve.Operation) (bool, error) {
	target, initial := targetOf(operation)
	for _, pkg := range []packages.Interface{target, initial} {
		if pkg == nil {
			continue
		}
		if custom, err := m.custom(pkg); err != nil || custom {
			return custom, err
		}
	}
	return false, nil
}

// runCustom runs an operation through a plugin's installer and records it in the installed repository,
// as the installer does in Composer's own repository.
func (m *Manager) runCustom(local resolve.LocalRepository, operation resolve.Operation) error {
	if err := m.Custom.Run(local, operation, customSteps{m}); err != nil {
		return err
	}
	switch op := operation.(type) {
	case resolve.InstallOperation:
		m.markForNotification(op.Package)
		return addIfMissing(local, op.Package)
	case resolve.UpdateOperation:
		if op.Initial.Data().PackageType() == op.Target.Data().PackageType() {
			m.markForNotification(op.Target)
		}
		if err := local.RemovePackage(op.Initial); err != nil {
			return err
		}
		return addIfMissing(local, op.Target)
	case resolve.UninstallOperation:
		return local.RemovePackage(op.Package)
	}
	return nil
}

// customSteps places files where a plugin's installer asks, with Pico's downloads and store.
type customSteps struct{ m *Manager }

func (s customSteps) Install(pkg packages.Interface, path string) error {
	return s.m.installCode(pkg, s.m.absolute(path), true)
}

func (s customSteps) Update(initial, target packages.Interface, path string) error {
	return s.m.updateCode(resolve.UpdateOperation{Initial: initial, Target: target})
}

func (s customSteps) Remove(pkg packages.Interface, path string) error {
	return s.m.removeCode(pkg, s.m.absolute(path), true)
}

func (s customSteps) InstallBinaries(pkg packages.Interface, path string) error {
	return s.m.Binaries.Install(pkg, s.m.absolute(path), true)
}

func (s customSteps) RemoveBinaries(pkg packages.Interface) error {
	return s.m.Binaries.Remove(pkg)
}

// isPluginPackage reports whether PluginInstaller installs pkg.
func isPluginPackage(pkg packages.Interface) bool {
	kind := pkg.Data().PackageType()
	return kind == "composer-plugin" || kind == "composer-installer"
}
