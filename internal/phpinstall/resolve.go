package phpinstall

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/picoconfig"
	"github.com/WendellAdriel/pico/internal/store"
)

// ChosenEnv holds the PHP_BINARY Pico exported for the build it chose, so commands Pico starts resolve
// the same choice instead of reading it as the user's PHP_BINARY.
const ChosenEnv = "PICO_PHP_CHOSEN"

// VersionFile is the fallback pin other version managers read too.
const VersionFile = ".php-version"

// Where a resolution came from.
const (
	FromEnv     = "PHP_BINARY"
	FromProject = picoconfig.FileName
	FromFile    = VersionFile
	FromGlobal  = "global"
	FromPath    = "PATH"
)

// Resolution is the PHP Pico runs, and what chose it.
type Resolution struct {
	// Binary is the php to run, "" when there is none.
	Binary string
	// Version and Set are the build asked for, empty for PHP_BINARY and PATH. Version is as written: 8,
	// 8.4 or 8.4.28.
	Version, Set string
	// Source is one of the From constants, and File the file that chose the version.
	Source, File string
	// Build is the installed build; Missing means the chosen one is not installed.
	Build   Installed
	Missing bool
	// IntelMac means the PATH PHP runs because StaticPHP has no full build for Intel Macs.
	IntelMac bool
}

// Managed reports whether Pico installed the PHP it runs.
func (r Resolution) Managed() bool { return r.Build.Dir != "" }

// Line is the version line to install for a missing build: 8.4 for 8.4.28, and 8 for a major alone.
func (r Resolution) Line() string { return LineOf(r.Version) }

// Resolve finds the PHP for dir: PHP_BINARY, then the nearest pico.config.yaml php and php-set, then the
// nearest .php-version, then the global choice, then php on PATH outside shimDir. The version and the
// set each take the first place that names them.
func (m *Manager) Resolve(dir, shimDir string, getenv func(string) (string, bool)) (Resolution, error) {
	// A PHP_BINARY Pico exported for the build it chose is not the user's, and neither is the shim,
	// which scripts get as PHP_BINARY when it comes first on PATH.
	if php, ok := getenv("PHP_BINARY"); ok && php != "" {
		if chosen, _ := getenv(ChosenEnv); chosen != php {
			if binary := lookPHP(php); !fsutil.IsSelf(binary) {
				return Resolution{Binary: binary, Source: FromEnv}, nil
			}
		}
	}
	var r Resolution
	setChosen := false
	for d := dir; ; d = filepath.Dir(d) {
		config, err := picoconfig.Load(d)
		// A parent folder's file is not this project's, so a broken one only stops a command run there.
		if err != nil && d == dir {
			return r, err
		}
		if r.Version == "" && config.PHP != "" {
			r.Version, r.Source, r.File = config.PHP, FromProject, filepath.Join(d, picoconfig.FileName)
		}
		if !setChosen && config.PHPSet != "" {
			r.Set, setChosen = config.PHPSet, true
		}
		if r.Version == "" {
			if r.Version = readVersionFile(filepath.Join(d, VersionFile)); r.Version != "" {
				r.Source, r.File = FromFile, filepath.Join(d, VersionFile)
			}
		}
		if (r.Version != "" && setChosen) || filepath.Dir(d) == d {
			break
		}
	}
	global, hasGlobal, err := m.Global()
	if err != nil {
		return r, err
	}
	if hasGlobal {
		if r.Version == "" {
			r.Version, r.Source, r.File = global.Line, FromGlobal, m.GlobalFile()
		}
		if !setChosen {
			r.Set, setChosen = global.Set, true
		}
	}
	if r.Set == "" {
		r.Set = Sets[0]
	}
	if !slices.Contains(Sets, r.Set) {
		return r, errors.New(picoconfig.FileName + ": php-set must be one of " + strings.Join(Sets, ", "))
	}
	// StaticPHP builds only minimal for Intel Macs, so a choice that names no set keeps the system PHP.
	r.IntelMac = m.Platform == "macos-x86_64" && !setChosen
	if r.Version == "" || r.IntelMac {
		return Resolution{Binary: pathPHP(shimDir, getenv), Source: FromPath, IntelMac: r.IntelMac && r.Version != ""}, nil
	}
	builds, err := m.Installed()
	if err != nil {
		return r, err
	}
	for _, b := range builds {
		if b.Set == r.Set && matchesVersion(b, r.Version) {
			r.Build, r.Binary = b, b.Binary()
			return r, nil
		}
	}
	r.Missing = true
	return r, nil
}

// matchesVersion reports whether b is the build a pin names: its major, its line, or its line for a patch,
// since Pico keeps only the newest patch of a line.
func matchesVersion(b Installed, version string) bool {
	if !strings.Contains(version, ".") {
		return strings.HasPrefix(b.Line, version+".")
	}
	return b.Line == LineOf(version)
}

// readVersionFile reads the version in a .php-version file, "" when it pins none. Only a version Pico
// can install pins one: other managers write values such as "system", and those keep the next choice.
func readVersionFile(path string) string {
	data, err := os.ReadFile(path) // #nosec G304 -- a project's version file.
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(string(data), "\n")
	if version := strings.TrimSpace(line); picoconfig.IsPHPVersion(version) {
		return version
	}
	return ""
}

// lookPHP is PHP_BINARY as Composer's PhpExecutableFinder reads it: an executable path, or a name on PATH.
func lookPHP(php string) string {
	if isExecutable(php) {
		return php
	}
	found, _ := exec.LookPath(php)
	return found
}

// SystemPHP is php on PATH, skipping the shim folder and any other link to Pico, so the shim never runs
// itself.
func SystemPHP(shimDir string, getenv func(string) (string, bool)) string {
	return pathPHP(shimDir, getenv)
}

func pathPHP(shimDir string, getenv func(string) (string, bool)) string {
	path, _ := getenv("PATH")
	return lookIn(path, "php", shimDir)
}

func lookIn(path, name, skip string) string {
	for _, dir := range filepath.SplitList(path) {
		if dir == "" || (skip != "" && filepath.Clean(dir) == filepath.Clean(skip)) {
			continue
		}
		if file := filepath.Join(dir, name); isExecutable(file) && !fsutil.IsSelf(file) {
			return file
		}
	}
	return ""
}

// ShimDir is the folder that holds the php shim: PICO_SHIM_DIR, or ~/.pico/bin.
func ShimDir(getenv func(string) (string, bool)) string {
	if dir, ok := getenv("PICO_SHIM_DIR"); ok && dir != "" {
		return dir
	}
	home, _ := getenv("HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return filepath.Join(home, ".pico", "bin")
}

func isExecutable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Mode()&0o111 != 0
}

// Local is the manager of the builds on this machine, without the index. Tests pick the platform with
// PICO_PHP_PLATFORM.
func Local(getenv func(string) (string, bool)) (*Manager, error) {
	data, err := store.DataDir(getenv)
	if err != nil {
		return nil, err
	}
	m := &Manager{Dir: filepath.Join(data, "pico", "php"), Platform: Platform()}
	if testing, _ := getenv("COMPOSER_TESTS_ARE_RUNNING"); testing != "" {
		if platform, ok := getenv("PICO_PHP_PLATFORM"); ok && platform != "" {
			m.Platform = platform
		}
	}
	return m, nil
}

// RunEnv is what a process needs to run r's build: PHP_BINARY, its folder first on PATH, and the shared
// php.ini. It is empty when Pico did not install the PHP r runs.
func (m *Manager) RunEnv(r Resolution, path string) map[string]string {
	if !r.Managed() {
		return nil
	}
	env := map[string]string{"PHP_BINARY": r.Binary, ChosenEnv: r.Binary, "PATH": r.Build.Dir}
	if path != "" {
		env["PATH"] += string(os.PathListSeparator) + path
	}
	for _, pair := range m.Env() {
		key, value, _ := strings.Cut(pair, "=")
		env[key] = value
	}
	return env
}

// LatestFor is the newest build a pin names: its line, or the newest line of a major such as 8.
func (m *Manager) LatestFor(ctx context.Context, set, version string) (Build, error) {
	line := LineOf(version)
	if !strings.Contains(version, ".") {
		lines, err := m.Lines(ctx, set)
		if err != nil {
			return Build{}, err
		}
		for _, l := range lines {
			if strings.HasPrefix(l, version+".") {
				line = l
			}
		}
	}
	return m.Latest(ctx, set, line)
}

// LinkShim creates dir/php, a link to pico that runs as the php shim, unless something is there already.
func LinkShim(dir, pico string) error {
	link := filepath.Join(dir, "php")
	if _, err := os.Lstat(link); err == nil {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.Symlink(pico, link)
}
