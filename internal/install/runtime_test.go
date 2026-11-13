package install

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/WendellAdriel/pico/internal/autoload"
	"github.com/WendellAdriel/pico/internal/binary"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/testphp"
	"github.com/WendellAdriel/pico/internal/ui"
)

// runtimeScript loads the project through vendor/autoload.php and asks InstalledVersions about it.
const runtimeScript = `require 'vendor/autoload.php';
use Composer\InstalledVersions as V;
echo json_encode([
	'packages' => V::getInstalledPackages(),
	'meta' => V::getInstalledPackagesByType('metapackage'),
	'installed' => [V::isInstalled('acme/linked'), V::isInstalled('acme/missing'), V::isInstalled('acme/copied', false)],
	'version' => [V::getVersion('acme/linked'), V::getPrettyVersion('acme/linked'), V::getReference('acme/linked'), V::getVersionRanges('acme/linked')],
	'path' => realpath(V::getInstallPath('acme/linked')),
	'root' => V::getRootPackage()['name'],
	'class' => class_exists('Acme\Linked\Thing'),
], JSON_UNESCAPED_SLASHES);`

// After an install and an autoload dump, PHP must load the installed classes, answer InstalledVersions
// queries from installed.php, and run the package's binary through its proxy.
func TestInstalledProjectRunsInPHP(t *testing.T) {
	project := managerFixture(t)
	t.Chdir(project)
	var errOut bytes.Buffer
	io := &ui.IO{Err: &errOut, Verbosity: ui.Normal}
	vendor := filepath.Join(project, "vendor")
	m := &Manager{IO: io, VendorDir: vendor, Cwd: project, Getenv: func(string) (string, bool) { return "", false },
		Binaries: &binary.Installer{IO: io, BinDir: filepath.Join(vendor, "bin"), BinCompat: "auto", VendorDir: vendor}}
	local := localRepository(t, vendor)
	if err := m.Execute(local, operations(t, local, managerSteps[0]), true); err != nil {
		t.Fatal(err)
	}
	if _, err := autoload.Dump(io, local, local.RootPackage, m, autoload.Options{VendorDir: vendor, Cwd: project, Suffix: "Runtime",
		PlatformCheck: "php-only", PrependAutoloader: true, PlatformFilter: platform.IgnoreNothing()}); err != nil {
		t.Fatal(err)
	}

	out, err := exec.CommandContext(t.Context(), testphp.Binary(), "-r", runtimeScript).CombinedOutput() // #nosec G204 -- PHP from the test environment.
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	linked, _ := filepath.EvalSymlinks(filepath.Join(project, "..", "packages", "linked"))
	want := `{"packages":["acme/app","acme/copied","acme/linked","acme/meta"],"meta":["acme/meta"],"installed":[true,false,true],` +
		`"version":["1.0.0.0","1.0.0","r1","1.0.0"],"path":"` + filepath.ToSlash(linked) + `","root":"acme/app","class":true}`
	if string(out) != want {
		t.Errorf("InstalledVersions\n got: %s\nwant: %s", out, want)
	}

	tool, err := exec.CommandContext(t.Context(), testphp.Binary(), filepath.Join("vendor", "bin", "tool")).CombinedOutput() // #nosec G204 -- the installed proxy.
	if err != nil || string(tool) != "tool" {
		t.Errorf("vendor/bin/tool printed %q (%v), want %q", tool, err, "tool")
	}
}
