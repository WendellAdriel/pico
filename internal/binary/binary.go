// Package binary ports Composer's BinaryInstaller: the proxies in the bin directory that run each
// package's declared binaries.
package binary

import (
	"bufio"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

var (
	// unsafeProxyChars cannot be embedded safely in a generated proxy.
	unsafeProxyChars = lazyregexp.New("[*$`\"&^|<>()%!;\\x00-\\x1f\\x7f]")
	shebangLine      = lazyregexp.New(`^#!(?:/[a-zA-Z0-9_.+-]+)*/([a-zA-Z0-9_.+][a-zA-Z0-9_.+-]*(?:[ \t][^\n]*)?)$`)
	envPrefix        = lazyregexp.New(`^env[ \t]+(?:-S[ \t]*)?`)
	phpInterpreter   = lazyregexp.New(`^php[0-9.]*(?:[ \t]|$)`)
	batchUnsafe      = lazyregexp.New("[\"\r\n\x1a]")
	phpOpening       = lazyregexp.New(`^(#![^\n]*\r?\n)?[\r\n\t ]*<\?php`)
)

// Installer is BinaryInstaller.
type Installer struct {
	IO *ui.IO
	// BinDir is config.bin-dir; it is created and resolved on first use.
	BinDir string
	// BinCompat is config.bin-compat: "auto", "full" or "proxy".
	BinCompat string
	// VendorDir is config.vendor-dir, or "" when a custom installer did not set one.
	VendorDir string
}

// skipped reports a bin left out for reason, in Composer's tagged line.
func (i *Installer) skipped(bin string, pkg packages.Interface, reason string) {
	ui.Report(i.IO, ui.Normal, ui.Warning("    <warning>Skipped installation of bin "+bin+" for package "+pkg.Name()+": "+reason+"</warning>",
		ui.Escape("Skipped "+bin+" of "+pkg.Name()), ui.Escape(strings.ToUpper(reason[:1])+reason[1:]+".")))
}

// notExecutable warns that a symlinked package's non-PHP bin cannot run, since Pico leaves its mode alone.
func (i *Installer) notExecutable(pkg packages.Interface, bin, binPath string) {
	composer := "    <warning>Bin " + bin + " for package " + pkg.Name() + " is not executable, and Composer does not change the permissions of a symlinked package's files. Make it executable in its source directory.</warning>"
	source := binPath
	if resolved, ok := fsutil.Realpath(binPath); ok {
		source = resolved
	}
	ui.Report(i.IO, ui.Normal, ui.Warning(composer, "Bin is not executable",
		"<pico-name>"+ui.Escape(pkg.Name())+"</pico-name> is a symlinked path package, so Pico leaves the permissions of "+ui.Escape(bin)+" alone. Make it executable in its source directory.",
	).WithTry(ui.Escape("chmod +x "+source)))
}

// warn reports composer's line, or Pico's card titled title with body.
func (i *Installer) warn(composer, title, body string) {
	ui.Report(i.IO, ui.Normal, ui.Warning(composer, ui.Escape(title), ui.Escape(body)))
}

// Install writes a proxy for each of the package's binaries and makes the binaries executable. A file
// already in the bin directory that is not one of Pico's links is kept.
func (i *Installer) Install(pkg packages.Interface, installPath string, warnOnOverwrite bool) error {
	binaries := Binaries(pkg)
	if len(binaries) == 0 {
		return nil
	}
	fsutil.WorkaroundFilesystemIssues()
	for _, bin := range binaries {
		if !IsSafeBinPath(bin) {
			i.skipped(bin, pkg, "the bin path contains invalid characters")
			continue
		}
		binPath := installPath + "/" + bin
		info, err := os.Stat(binPath)
		if err != nil {
			i.skipped(bin, pkg, "file not found in package")
			continue
		}
		if info.IsDir() {
			i.skipped(bin, pkg, "found a directory at that path")
			continue
		}
		if !IsBinPathInsidePackage(installPath, binPath) {
			i.skipped(bin, pkg, "the bin resolves to a path outside of the package directory")
			continue
		}
		if !fsutil.IsAbsolutePath(binPath) {
			if binPath, err = realpath(binPath); err != nil {
				i.skipped(bin, pkg, "the bin path could not be resolved")
				continue
			}
		}
		if err := i.initializeBinDir(); err != nil {
			return err
		}
		link := i.BinDir + "/" + fsutil.Basename(bin)
		if fsutil.Exists(link) {
			if !isLink(link) {
				if warnOnOverwrite {
					i.warn("    Skipped installation of bin "+bin+" for package "+pkg.Name()+": name conflicts with an existing file",
						"Skipped "+bin+" of "+pkg.Name(), "A file with that name is already in the bin folder.")
				}
				continue
			}
			if sameRealpath(link, binPath) {
				if err := os.Remove(link); err != nil {
					return err
				}
			}
		}
		installed, err := i.installProxies(pkg, bin, binPath, link)
		if err != nil {
			return err
		}
		if !installed {
			continue
		}
		// A symlinked install dir (path repositories) holds files Pico does not own, so their mode stays.
		if isLink(strings.TrimRight(installPath, `/\`)) {
			if head, err := readHead(binPath, 500); !fsutil.IsExecutable(binPath) && (err != nil || !phpOpening.MatchString(head)) {
				i.notExecutable(pkg, bin, binPath)
			}
			continue
		}
		_ = os.Chmod(binPath, 0o777&^fsutil.Umask())
	}
	return nil
}

// installProxies writes the bin's proxies. It reports false when the path cannot appear in a .bat proxy,
// which skips the bin.
func (i *Installer) installProxies(pkg packages.Interface, bin, binPath, link string) (bool, error) {
	compat := i.BinCompat
	if compat == "auto" && fsutil.IsWindowsSubsystemForLinux() {
		compat = "full"
	}
	if compat != "full" {
		return true, i.installUnixyProxy(binPath, link)
	}
	if batchUnsafe.MatchString(binPath) || batchUnsafe.MatchString(i.BinDir) {
		i.skipped(bin, pkg, "the path contains a double quote or line break, which cannot be used in a Windows bin proxy")
		return false, nil
	}
	if !strings.HasSuffix(binPath, ".bat") {
		if err := i.installUnixyProxy(binPath, link); err != nil {
			return true, err
		}
		link += ".bat"
		if fsutil.Exists(link) {
			i.warn("    Skipped installation of bin "+bin+".bat proxy for package "+pkg.Name()+": a .bat proxy was already installed",
				"Skipped the "+bin+".bat proxy of "+pkg.Name(), "A .bat proxy is already installed.")
		}
	}
	if fsutil.Exists(link) {
		return true, nil
	}
	code, err := windowsProxy(binPath, link)
	if err != nil {
		return true, err
	}
	return true, writeExecutable(link, code)
}

func (i *Installer) installUnixyProxy(binPath, link string) error {
	code, err := i.unixyProxy(binPath, link)
	if err != nil {
		return err
	}
	return writeExecutable(link, code)
}

func writeExecutable(path, content string) error {
	if err := fsutil.SafeFilePutContents(path, []byte(content), 0o666); err != nil {
		return err
	}
	_ = os.Chmod(path, 0o777&^fsutil.Umask())
	return nil
}

// Remove deletes the package's proxies, and the bin directory when nothing else is left in it.
func (i *Installer) Remove(pkg packages.Interface) error {
	if err := i.initializeBinDir(); err != nil {
		return err
	}
	binaries := Binaries(pkg)
	if len(binaries) == 0 {
		return nil
	}
	for _, bin := range binaries {
		link := i.BinDir + "/" + fsutil.Basename(bin)
		if isLink(link) || fsutil.Exists(link) {
			if err := os.Remove(link); err != nil {
				return err
			}
		}
		if fsutil.IsFile(link + ".bat") {
			if err := os.Remove(link + ".bat"); err != nil {
				return err
			}
		}
	}
	if entries, err := os.ReadDir(i.BinDir); err == nil && len(entries) == 0 {
		_ = os.Remove(i.BinDir)
	}
	return nil
}

func (i *Installer) initializeBinDir() error {
	if err := os.MkdirAll(i.BinDir, 0o777); err != nil { // #nosec G301 -- Composer's mode; the umask applies.
		return err
	}
	resolved, err := realpath(i.BinDir)
	if err != nil {
		return err
	}
	i.BinDir = resolved
	return nil
}

// Binaries is the package's bin list.
func Binaries(pkg packages.Interface) []string {
	bins := pkg.Data().Binaries
	if bins == nil {
		return nil
	}
	list := make([]string, 0, bins.Len())
	for _, bin := range bins.Values() {
		list = append(list, phpjson.ToString(bin))
	}
	return list
}

// IsSafeBinPath rejects the characters a package-relative bin path cannot carry into a proxy.
func IsSafeBinPath(bin string) bool { return !unsafeProxyChars.MatchString(bin) }

// IsBinPathInsidePackage reports whether the bin, with every symlink resolved, is inside the package,
// so a package cannot make Pico chmod or proxy a file elsewhere (GHSA-96h3-5x6v-m776).
func IsBinPathInsidePackage(installPath, binPath string) bool {
	realBin, errBin := realpath(binPath)
	realInstall, errInstall := realpath(installPath)
	return errBin == nil && errInstall == nil && strings.HasPrefix(realBin, realInstall+string(filepath.Separator))
}

// DetermineCaller is BinaryInstaller::determineBinaryCaller: how a .bat proxy runs the bin.
func DetermineCaller(bin string) (string, error) {
	if strings.HasSuffix(bin, ".bat") || strings.HasSuffix(bin, ".exe") {
		return "call", nil
	}
	f, err := os.Open(bin) // #nosec G304 -- a package's declared bin.
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if caller, ok := shebangCaller(strings.TrimRight(line, " \t\r\n")); ok {
		return caller, nil
	}
	return "php", nil
}

// shebangCaller returns the command a shebang runs, with its arguments, unless it cannot be used.
func shebangCaller(shebang string) (string, bool) {
	match := shebangLine.FindStringSubmatch(shebang)
	if match == nil || unsafeProxyChars.MatchString(match[1]) {
		return "", false
	}
	caller := envPrefix.ReplaceAllLiteralString(match[1], "")
	if caller == "" || caller == "env" {
		return "", false
	}
	if caller[0] == '-' {
		return "env " + caller, true
	}
	return caller, true
}

func windowsProxy(bin, link string) (string, error) {
	caller, err := DetermineCaller(bin)
	if err != nil {
		return "", err
	}
	target := fsutil.FindShortestPath(link, bin, false, false)
	if phpInterpreter.MatchString(caller) {
		target = strings.TrimSuffix(fsutil.Basename(link), ".bat")
	}
	return "@ECHO OFF\r\n" +
		"setlocal DISABLEDELAYEDEXPANSION\r\n" +
		"SET \"BIN_TARGET=%~dp0/" + strings.ReplaceAll(target, "%", "%%") + "\"\r\n" +
		"SET \"COMPOSER_RUNTIME_BIN_DIR=%~dp0\"\r\n" +
		caller + " \"%BIN_TARGET%\" %*\r\n", nil
}

func (i *Installer) unixyProxy(bin, link string) (string, error) {
	binPath := fsutil.FindShortestPath(link, bin, false, false)
	head, err := readHead(bin, 500)
	if err != nil {
		return "", err
	}
	match := phpOpening.FindStringSubmatchIndex(head)
	if match == nil {
		return strings.NewReplacer("@BIN_DIR@", shellQuote(fsutil.Dirname(binPath)), "@BIN_FILE@", shellQuote(fsutil.Basename(binPath))).Replace(shellProxy), nil
	}
	shebang := ""
	if match[2] >= 0 {
		shebang = strings.TrimRight(head[match[2]:match[3]], " \t\r\n")
	}
	proxyShebang := "#!/usr/bin/env php"
	if caller, ok := shebangCaller(shebang); ok && phpInterpreter.MatchString(caller) {
		proxyShebang = shebang
	}
	exported := fsutil.FindShortestPathCode(link, bin, false, true, false)
	comment := strings.ReplaceAll(strings.NewReplacer("\r", " ", "\n", " ").Replace(binPath), "*/", "* /")
	globals := "$GLOBALS['_composer_bin_dir'] = __DIR__;\n"
	hack1, hack2 := "", ""
	if i.VendorDir != "" {
		vendorReal, err := realpath(i.VendorDir)
		if err != nil {
			vendorReal = i.VendorDir
		}
		globals += "$GLOBALS['_composer_autoload_path'] = " + fsutil.FindShortestPathCode(link, vendorReal+"/autoload.php", false, true, false) + ";\n"
	}
	if fsutil.NormalizePath(bin) == fsutil.NormalizePath(i.VendorDir+"/phpunit/phpunit/phpunit") {
		globals += "$GLOBALS['__PHPUNIT_ISOLATION_EXCLUDE_LIST'] = $GLOBALS['__PHPUNIT_ISOLATION_BLACKLIST'] = array(realpath(" + exported + "));\n"
		hack1 = "'phpvfscomposer://'."
		hack2 = phpunitStreamRead
	}
	hint, stream := "", ""
	if strings.Trim(head[match[0]:match[1]], " \t\n\r\x00\x0b") != "<?php" {
		hint = " using a stream wrapper to prevent the shebang from being output on PHP<8\n *"
		stream = strings.NewReplacer("@HACK1@", hack1, "@HACK2@", hack2, "@EXPORTED@", exported).Replace(streamProxy)
	}
	return proxyShebang + "\n<?php\n\n/**\n * Proxy PHP file generated by Composer\n *\n * This file includes the referenced bin path (" + comment + ")\n *" +
		hint + "\n * @generated\n */\n\nnamespace Composer;\n\n" + globals + "\n" + stream + "\nreturn include " + exported + ";\n", nil
}

// shellQuote makes a POSIX shell read the string as one literal word, on every OS.
func shellQuote(arg string) string {
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

func readHead(path string, limit int64) (string, error) {
	f, err := os.Open(path) // #nosec G304 -- a package's declared bin.
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit))
	return string(data), err
}

// realpath is PHP's realpath: absolute, with every symlink resolved, failing for a missing path.
func realpath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return filepath.Abs(resolved)
}

func sameRealpath(a, b string) bool {
	ra, errA := realpath(a)
	rb, errB := realpath(b)
	return errA == nil && errB == nil && ra == rb
}

func isLink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&fs.ModeSymlink != 0
}

const shellProxy = `#!/usr/bin/env sh

# Support bash to support ` + "`source`" + ` with fallback on $0 if this does not run with bash
# https://stackoverflow.com/a/35006505/6512
selfArg="$BASH_SOURCE"
if [ -z "$selfArg" ]; then
    selfArg="$0"
fi

self=$(realpath "$selfArg" 2> /dev/null)
if [ -z "$self" ]; then
    self="$selfArg"
fi

dir=$(cd "${self%[/\\]*}" > /dev/null; cd @BIN_DIR@ && pwd)

if [ -d /proc/cygdrive ]; then
    case $(which php) in
        $(readlink -n /proc/cygdrive)/*)
            # We are in Cygwin using Windows php, so the path must be translated
            dir=$(cygpath -m "$dir");
            ;;
    esac
fi

export COMPOSER_RUNTIME_BIN_DIR="$(cd "${self%[/\\]*}" > /dev/null; pwd)"

# If bash is sourcing this file, we have to source the target as well
bashSource="$BASH_SOURCE"
if [ -n "$bashSource" ]; then
    if [ "$bashSource" != "$0" ]; then
        source "${dir}/"@BIN_FILE@ "$@"
        return
    fi
fi

exec "${dir}/"@BIN_FILE@ "$@"
`

const phpunitStreamRead = `
                $data = str_replace('__DIR__', var_export(dirname($this->realpath), true), $data);
                $data = str_replace('__FILE__', var_export($this->realpath, true), $data);`

const streamProxy = `if (PHP_VERSION_ID < 80000) {
    if (!class_exists('Composer\BinProxyWrapper')) {
        /**
         * @internal
         */
        final class BinProxyWrapper
        {
            private $handle;
            private $position;
            private $realpath;

            public function stream_open($path, $mode, $options, &$opened_path)
            {
                // get rid of phpvfscomposer:// prefix for __FILE__ & __DIR__ resolution
                $opened_path = substr($path, 17);
                $this->realpath = realpath($opened_path) ?: $opened_path;
                $opened_path = @HACK1@$this->realpath;
                $this->handle = fopen($this->realpath, $mode);
                $this->position = 0;

                return (bool) $this->handle;
            }

            public function stream_read($count)
            {
                $data = fread($this->handle, $count);

                if ($this->position === 0) {
                    $data = preg_replace('{^#!.*\r?\n}', '', $data);
                }@HACK2@

                $this->position += strlen($data);

                return $data;
            }

            public function stream_cast($castAs)
            {
                return $this->handle;
            }

            public function stream_close()
            {
                fclose($this->handle);
            }

            public function stream_lock($operation)
            {
                return $operation ? flock($this->handle, $operation) : true;
            }

            public function stream_seek($offset, $whence)
            {
                if (0 === fseek($this->handle, $offset, $whence)) {
                    $this->position = ftell($this->handle);
                    return true;
                }

                return false;
            }

            public function stream_tell()
            {
                return $this->position;
            }

            public function stream_eof()
            {
                return feof($this->handle);
            }

            public function stream_stat()
            {
                return array();
            }

            public function stream_set_option($option, $arg1, $arg2)
            {
                return true;
            }

            public function url_stat($path, $flags)
            {
                $path = substr($path, 17);
                if (file_exists($path)) {
                    return stat($path);
                }

                return false;
            }
        }
    }

    if (
        (function_exists('stream_get_wrappers') && in_array('phpvfscomposer', stream_get_wrappers(), true))
        || (function_exists('stream_wrapper_register') && stream_wrapper_register('phpvfscomposer', 'Composer\BinProxyWrapper'))
    ) {
        return include("phpvfscomposer://" . @EXPORTED@);
    }
}
`
