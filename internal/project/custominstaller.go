package project

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/WendellAdriel/pico/internal/install"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/script"
)

// installPaths gives install paths as InstallationManager does, plugins' installers included.
func (p *Project) installPaths() *install.Manager {
	return &install.Manager{VendorDir: p.VendorDir, Cwd: p.Dir, Custom: p.customInstallerFor()}
}

// customInstaller runs the package types an installer from a plugin supports through the host, as
// InstallationManager does once a plugin adds the installer.
type customInstaller struct {
	p *Project
	// handles caches the host's answer per package type until plugins add or remove an installer.
	handles    map[string]bool
	installers int
	paths      map[string]string
	mu         sync.Mutex
}

// customInstallerFor is the manager's side for plugins' installers, nil under --no-plugins.
func (p *Project) customInstallerFor() install.CustomInstaller {
	if p.pluginRun == nil || p.pluginRun.Disabled {
		return nil
	}
	if p.custom == nil {
		p.custom = &customInstaller{p: p}
	}
	return p.custom
}

// Handles implements install.CustomInstaller. Without an installer from a plugin, the host is not asked.
func (c *customInstaller) Handles(pkg packages.Interface) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.p.pluginInstallers) == 0 || !c.p.PluginsLoaded() {
		return false, nil
	}
	if c.installers != c.p.installersChanged {
		c.handles, c.paths, c.installers = map[string]bool{}, map[string]string{}, c.p.installersChanged
	}
	kind := pkg.Data().PackageType()
	if handles, ok := c.handles[kind]; ok {
		return handles, nil
	}
	handles, err := c.p.scriptHost.InstallerHandles(c.p.scripts, kind)
	if err != nil {
		return false, err
	}
	c.handles[kind] = handles
	return handles, nil
}

// InstallPath implements install.CustomInstaller.
func (c *customInstaller) InstallPath(pkg packages.Interface) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := pkg.Name() + " " + pkg.Version()
	if path, ok := c.paths[key]; ok {
		return path, nil
	}
	path, err := c.p.scriptHost.InstallerPath(c.p.scripts, dumpPackage(pkg))
	if err != nil {
		return "", err
	}
	c.paths[key] = path
	return path, nil
}

// Run implements install.CustomInstaller. The installer's DownloadManager calls name the packages by
// Composer's dumps, which map back to the operation's packages.
func (c *customInstaller) Run(local resolve.LocalRepository, operation resolve.Operation, steps install.CustomSteps) error {
	installed, err := repository.CanonicalPackages(local)
	if err != nil {
		return err
	}
	var data map[string]any
	var involved []packages.Interface
	switch op := operation.(type) {
	case resolve.InstallOperation:
		data = map[string]any{"kind": "install", "package": dumpPackage(op.Package)}
		involved = []packages.Interface{op.Package}
	case resolve.UpdateOperation:
		data = map[string]any{"kind": "update", "initial": dumpPackage(op.Initial), "target": dumpPackage(op.Target)}
		involved = []packages.Interface{op.Initial, op.Target}
	case resolve.UninstallOperation:
		data = map[string]any{"kind": "uninstall", "package": dumpPackage(op.Package)}
		involved = []packages.Interface{op.Package}
	default:
		return nil
	}
	find := func(raw json.RawMessage) (packages.Interface, error) {
		return findDumped(raw, involved, "which the operation does not include")
	}
	return c.p.scriptHost.RunInstaller(c.p.scripts, data, dumpAll(installed), func(step script.FileStep) error {
		switch step.Step {
		case "install", "update", "remove", "installBinaries", "removeBinaries":
		default:
			// Pico downloaded every package before the operations ran.
			return nil
		}
		pkg, err := find(step.Package)
		if err != nil {
			return err
		}
		switch step.Step {
		case "install":
			return steps.Install(pkg, step.TargetDir)
		case "remove":
			return steps.Remove(pkg, step.TargetDir)
		case "installBinaries":
			return steps.InstallBinaries(pkg, step.TargetDir)
		case "removeBinaries":
			return steps.RemoveBinaries(pkg)
		}
		initial, err := find(step.Previous)
		if err != nil {
			return err
		}
		return steps.Update(initial, pkg, step.TargetDir)
	})
}

// findDumped is the package among candidates that Composer's dump raw names, by name, pretty version and
// references, since an update between two commits of one branch keeps the pretty version.
func findDumped(raw json.RawMessage, candidates []packages.Interface, missing string) (packages.Interface, error) {
	var dumped struct {
		Name, Version string
		Source, Dist  *struct{ Reference string }
	}
	if err := json.Unmarshal(raw, &dumped); err != nil {
		return nil, err
	}
	for _, pkg := range candidates {
		data := pkg.Data()
		if pkg.Name() != strings.ToLower(dumped.Name) || pkg.PrettyVersion() != dumped.Version ||
			dumped.Source != nil && dumped.Source.Reference != ptrString(data.SourceReference) ||
			dumped.Dist != nil && dumped.Dist.Reference != ptrString(data.DistReference) {
			continue
		}
		return pkg, nil
	}
	return nil, fmt.Errorf("a plugin asked Pico to act on %s %s, %s", dumped.Name, dumped.Version, missing)
}

func ptrString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
