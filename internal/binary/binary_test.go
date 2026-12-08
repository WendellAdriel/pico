package binary

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
	"github.com/WendellAdriel/pico/internal/ui"
)

var toolFiles = map[string]string{
	"bin/php-tool":        "#!/usr/bin/env php\n<?php echo 'hi';\n",
	"bin/plain.php":       "<?php\necho 1;\n",
	"bin/php82":           "#!/usr/bin/php8.2 -d memory_limit=1G\n<?php\n",
	"bin/crlf":            "#!/usr/bin/env php\r\n<?php\r\n",
	"bin/indented":        "#!/usr/bin/env php\n\n  <?php\n",
	"bin/script.sh":       "#!/bin/bash\necho hi\n",
	"bin/envbash":         "#!/usr/bin/env -S bash -e\necho\n",
	"bin/envopt":          "#!/usr/bin/env -i bash\necho\n",
	"bin/tool.bat":        "@echo off\r\n",
	"bin/with space's":    "#!/bin/sh\necho\n",
	"bin/unsafe-shebang":  "#!/bin/sh -c 'x;y'\n",
	"bin/node-tool":       "#!/usr/bin/node\nconsole.log(1)\n",
	"bin/100%":            "#!/bin/sh\n",
	"bin/conflict":        "#!/bin/sh\n",
	"bin/not-php-shebang": "#!/usr/bin/python3\n<?php\n",
	"bin/q\"uote":         "#!/bin/sh\n",
}

var toolBins = []string{
	"bin/php-tool", "bin/plain.php", "bin/php82", "bin/crlf", "bin/indented", "bin/script.sh", "bin/envbash", "bin/envopt",
	"bin/tool.bat", "bin/with space's", "bin/unsafe-shebang", "bin/node-tool", "bin/100%", "bin/conflict", "bin/not-php-shebang",
	"bin/evil;rm", "bin/missing", "bin/dir", "bin/escape",
}

// project lays out a vendor directory with one package of tricky binaries and PHPUnit.
func project(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tools := filepath.Join(root, "vendor", "acme", "tools")
	for name, content := range toolFiles {
		write(t, filepath.Join(tools, name), content)
	}
	if err := os.MkdirAll(filepath.Join(tools, "bin", "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "outside.sh"), "#!/bin/sh\n")
	if err := os.Symlink("../../../../outside.sh", filepath.Join(tools, "bin", "escape")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "vendor", "phpunit", "phpunit", "phpunit"), "#!/usr/bin/env php\n<?php\n")
	write(t, filepath.Join(root, "vendor", "bin", "conflict"), "user file\n")
	return root
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func pkg(t *testing.T, name string, bins []string) packages.Interface {
	t.Helper()
	config := phpjson.NewArray()
	config.SetString("name", name)
	config.SetString("version", "1.0.0")
	list := phpjson.NewArray()
	for _, bin := range bins {
		list.Append(bin)
	}
	config.SetString("bin", list)
	p, err := packages.Loader{}.Load(config, packages.KindComplete)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// snapshot lists every file under dir with its mode and content.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			target, _ := os.Readlink(path)
			files[rel] = "link " + target
			return nil
		}
		data, err := os.ReadFile(path) // #nosec G122 -- a test tree.
		files[rel] = fmt.Sprintf("%o %s", info.Mode().Perm(), data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// Every proxy Composer writes, and every warning, must come out the same, for each bin-compat value.
func TestInstallMatchesComposer(t *testing.T) {
	for _, compat := range []string{"auto", "proxy", "full"} {
		composerRoot, picoRoot := project(t), project(t)
		var want struct {
			Files  map[string]string `json:"files"`
			Output string            `json:"output"`
		}
		testphp.Composer(t, `
			$root = $input['root'];
			$io = new Composer\IO\BufferIO('', Symfony\Component\Console\Output\OutputInterface::VERBOSITY_NORMAL);
			$installer = new Composer\Installer\BinaryInstaller($io, $root.'/vendor/bin', $input['compat'], null, $root.'/vendor');
			$tools = new Composer\Package\CompletePackage('acme/tools', '1.0.0.0', '1.0.0');
			$tools->setBinaries($input['bins']);
			$installer->installBinaries($tools, $root.'/vendor/acme/tools');
			$phpunit = new Composer\Package\CompletePackage('phpunit/phpunit', '1.0.0.0', '1.0.0');
			$phpunit->setBinaries(['phpunit']);
			$installer->installBinaries($phpunit, $root.'/vendor/phpunit/phpunit');
			$files = [];
			$it = new RecursiveIteratorIterator(new RecursiveDirectoryIterator($root.'/vendor', FilesystemIterator::SKIP_DOTS));
			foreach ($it as $file) {
				$rel = substr($file->getPathname(), strlen($root.'/vendor/'));
				$files[$rel] = is_link($file->getPathname()) ? 'link '.readlink($file->getPathname()) : sprintf('%o %s', fileperms($file->getPathname()) & 0777, file_get_contents($file->getPathname()));
			}
			echo json_encode(['files' => $files, 'output' => $io->getOutput()]);
		`, map[string]any{"root": composerRoot, "compat": compat, "bins": toolBins}, &want)

		var errOut bytes.Buffer
		installer := &Installer{IO: &ui.IO{Err: &errOut, Verbosity: ui.Normal}, BinDir: filepath.Join(picoRoot, "vendor", "bin"), BinCompat: compat, VendorDir: filepath.Join(picoRoot, "vendor")}
		if err := installer.Install(pkg(t, "acme/tools", toolBins), filepath.Join(picoRoot, "vendor", "acme", "tools"), true); err != nil {
			t.Fatal(err)
		}
		if err := installer.Install(pkg(t, "phpunit/phpunit", []string{"phpunit"}), filepath.Join(picoRoot, "vendor", "phpunit", "phpunit"), true); err != nil {
			t.Fatal(err)
		}
		got := snapshot(t, filepath.Join(picoRoot, "vendor"))
		if len(want.Files) < 10 {
			t.Fatalf("%s: Composer wrote only %d files", compat, len(want.Files))
		}
		var names []string
		for name := range want.Files {
			names = append(names, name)
		}
		for name := range got {
			if _, ok := want.Files[name]; !ok {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		for _, name := range names {
			if got[name] != want.Files[name] {
				t.Errorf("%s: %s\n got: %q\nwant: %q", compat, name, got[name], want.Files[name])
			}
		}
		if errOut.String() != ui.Format(want.Output, false) {
			t.Errorf("%s: output\n got: %q\nwant: %q", compat, errOut.String(), want.Output)
		}
	}
}

// A bin a .bat proxy cannot name keeps its mode, as Composer skips it before the chmod.
func TestUnrepresentableBinKeepsItsMode(t *testing.T) {
	composerRoot, picoRoot := t.TempDir(), t.TempDir()
	for _, root := range []string{composerRoot, picoRoot} {
		write(t, filepath.Join(root, "vendor", `q"uote`, "tool", "bin", "run"), "#!/bin/sh\n")
	}
	var want struct {
		Files  map[string]string `json:"files"`
		Output string            `json:"output"`
	}
	testphp.Composer(t, `
		$root = $input['root'];
		$io = new Composer\IO\BufferIO('', Symfony\Component\Console\Output\OutputInterface::VERBOSITY_NORMAL);
		$installer = new Composer\Installer\BinaryInstaller($io, $root.'/vendor/bin', 'full', null, $root.'/vendor');
		$tool = new Composer\Package\CompletePackage('q/tool', '1.0.0.0', '1.0.0');
		$tool->setBinaries(['bin/run']);
		$installer->installBinaries($tool, $root.'/vendor/q"uote/tool');
		$files = [];
		$it = new RecursiveIteratorIterator(new RecursiveDirectoryIterator($root.'/vendor', FilesystemIterator::SKIP_DOTS));
		foreach ($it as $file) {
			$files[substr($file->getPathname(), strlen($root.'/vendor/'))] = sprintf('%o', fileperms($file->getPathname()) & 0777);
		}
		echo json_encode(['files' => $files, 'output' => $io->getOutput()]);
	`, map[string]any{"root": composerRoot}, &want)

	var errOut bytes.Buffer
	vendor := filepath.Join(picoRoot, "vendor")
	installer := &Installer{IO: &ui.IO{Err: &errOut, Verbosity: ui.Normal}, BinDir: filepath.Join(vendor, "bin"), BinCompat: "full", VendorDir: vendor}
	if err := installer.Install(pkg(t, "q/tool", []string{"bin/run"}), filepath.Join(vendor, `q"uote`, "tool"), true); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(vendor, `q"uote`, "tool", "bin", "run"))
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%o", info.Mode().Perm()); got != want.Files[`q"uote/tool/bin/run`] {
		t.Errorf("mode %s, want %s", got, want.Files[`q"uote/tool/bin/run`])
	}
	if errOut.String() != ui.Format(want.Output, false) {
		t.Errorf("output\n got: %q\nwant: %q", errOut.String(), want.Output)
	}
}

// Removing a package deletes its proxies, including .bat ones, and an emptied bin directory.
func TestRemoveDeletesProxiesAndEmptyBinDir(t *testing.T) {
	root := project(t)
	if err := os.Remove(filepath.Join(root, "vendor", "bin", "conflict")); err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	installer := &Installer{IO: &ui.IO{Err: &errOut, Verbosity: ui.Normal}, BinDir: filepath.Join(root, "vendor", "bin"), BinCompat: "full", VendorDir: filepath.Join(root, "vendor")}
	tools := pkg(t, "acme/tools", []string{"bin/php-tool", "bin/script.sh"})
	if err := installer.Install(tools, filepath.Join(root, "vendor", "acme", "tools"), true); err != nil {
		t.Fatal(err)
	}
	if err := installer.Remove(tools); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "vendor", "bin")); !os.IsNotExist(err) {
		t.Fatalf("bin dir still there: %v", snapshot(t, filepath.Join(root, "vendor", "bin")))
	}
}

// A symlinked package's bins keep their mode, and only a non-PHP bin that cannot run gets a warning
// (Composer a0cbd0659); a package copied into vendor still has its bins made executable.
func TestInstallLeavesBinsOfSymlinkedPackagesAlone(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "src", "tool")
	for name, body := range map[string]string{"bin/run.sh": "#!/bin/sh\necho hi\n", "bin/tool": "#!/usr/bin/env php\n<?php echo 1;\n", "bin/ready": "#!/bin/sh\n"} {
		mode := os.FileMode(0o644)
		if name == "bin/ready" {
			mode = 0o755
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(source, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(source, name), []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(source, name), mode); err != nil {
			t.Fatal(err)
		}
	}
	vendor := filepath.Join(root, "vendor")
	if err := os.MkdirAll(filepath.Join(vendor, "acme"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(source, filepath.Join(vendor, "acme", "tool")); err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	installer := &Installer{IO: &ui.IO{Err: &errOut, Verbosity: ui.Normal}, BinDir: filepath.Join(vendor, "bin"), BinCompat: "full", VendorDir: vendor}
	if err := installer.Install(pkg(t, "acme/tool", []string{"bin/run.sh", "bin/tool", "bin/ready"}), filepath.Join(vendor, "acme", "tool"), true); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]os.FileMode{"bin/run.sh": 0o644, "bin/tool": 0o644, "bin/ready": 0o755} {
		if info, err := os.Stat(filepath.Join(source, name)); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: mode %v, %v; want %o", name, info.Mode().Perm(), err, want)
		}
	}
	want := "    Bin bin/run.sh for package acme/tool is not executable, and Composer does not change the permissions of a symlinked package's files. Make it executable in its source directory.\n"
	if errOut.String() != want {
		t.Errorf("output\n got: %q\nwant: %q", errOut.String(), want)
	}
}
