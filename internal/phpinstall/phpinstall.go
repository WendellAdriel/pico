// Package phpinstall installs StaticPHP's prebuilt PHP binaries side by side, one folder per set and
// patch, and checks every download against the SHA-256 the index publishes (decision 0019).
package phpinstall

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/archive"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/transport"
)

var patchVersion = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// Index is StaticPHP's index of prebuilt binaries. It redirects to files.static-php.dev.
const Index = "https://dl.static-php.dev/v3/php-bin"

// Sets are the extension sets StaticPHP publishes, the default first.
var Sets = []string{"common", "bulk", "minimal"}

// HTTP is the part of transport.Downloader the manager uses.
type HTTP interface {
	Get(ctx context.Context, url string, opts transport.Options) (*transport.Response, error)
	Copy(ctx context.Context, url, to string, opts transport.Options) (*transport.Response, error)
}

// Manager finds, installs and removes builds.
type Manager struct {
	HTTP HTTP
	// Index is the index base URL, Index outside tests.
	Index string
	// Dir holds the builds as <set>/<patch>/php.
	Dir string
	// Cache holds verified archives as <set>/<file>.
	Cache string
	// Platform is StaticPHP's name for this machine, such as linux-x86_64.
	Platform string
}

// Build is one published binary for this platform.
type Build struct {
	Set, Line, Version string
	File, URL, SHA256  string
	Size               int64
	// Extensions are the ones the build command names; the build may add a few on its own.
	Extensions []string
}

// Installed is a build on disk.
type Installed struct {
	Set, Line, Version, Dir string
}

// Binary is the build's php.
func (i Installed) Binary() string { return filepath.Join(i.Dir, "php") }

// Result is what Install did.
type Result struct {
	Build Build
	Dir   string
	// Current means the build was already installed, and nothing changed.
	Current bool
	// Cached means the archive came from the cache instead of a download.
	Cached bool
	// Removed are the older patches of the line that the install replaced.
	Removed []string
}

// NotBuiltError is a set that has no build for this platform.
type NotBuiltError struct{ Set, Line, Platform string }

func (e *NotBuiltError) Error() string {
	return fmt.Sprintf("StaticPHP has no %s build of PHP %s for %s", e.Set, e.Line, e.Platform)
}

// UnknownLineError is a version line the index does not list.
type UnknownLineError struct {
	Line  string
	Lines []string
}

func (e *UnknownLineError) Error() string {
	return fmt.Sprintf("StaticPHP has no PHP %s build; it builds %s", e.Line, strings.Join(e.Lines, ", "))
}

// ChecksumError is a download whose SHA-256 differs from the index.
type ChecksumError struct{ File, Want, Got string }

func (e *ChecksumError) Error() string {
	return fmt.Sprintf("%s does not match its checksum: expected sha256 %s, got %s", e.File, e.Want, e.Got)
}

// Platform is StaticPHP's name for the machine Pico runs on.
func Platform() string {
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	osName := map[string]string{"linux": "linux", "darwin": "macos"}[runtime.GOOS]
	return osName + "-" + arch
}

type versionsFile struct {
	Latest       map[string]string `json:"latest"`
	VersionFiles map[string]string `json:"version-files"`
}

type versionFile struct {
	PHPVersion   string `json:"php-version"`
	BuildCommand string `json:"build-command"`
	Artifacts    map[string]struct {
		CLI struct {
			File   string `json:"file"`
			Size   int64  `json:"size"`
			SHA256 string `json:"sha256"`
		} `json:"cli"`
	} `json:"artifacts"`
}

// Lines lists the version lines the index has for set, oldest first.
func (m *Manager) Lines(ctx context.Context, set string) ([]string, error) {
	versions, err := m.versions(ctx, set)
	if err != nil {
		return nil, err
	}
	return sortedLines(versions.Latest), nil
}

// Latest is the newest patch of line in set, for this platform.
func (m *Manager) Latest(ctx context.Context, set, line string) (Build, error) {
	versions, err := m.versions(ctx, set)
	if err != nil {
		return Build{}, err
	}
	name, ok := versions.VersionFiles[line]
	if _, listed := versions.Latest[line]; !ok || !listed {
		return Build{}, &UnknownLineError{Line: line, Lines: sortedLines(versions.Latest)}
	}
	var file versionFile
	if err := m.getJSON(ctx, m.url(set, name), &file); err != nil {
		return Build{}, err
	}
	artifact, ok := file.Artifacts[m.Platform]
	if !ok || artifact.CLI.File == "" {
		return Build{}, &NotBuiltError{Set: set, Line: line, Platform: m.Platform}
	}
	// The version and file name become paths on disk, and the checksum comes from the same index.
	cliFile := artifact.CLI.File
	if !patchVersion.MatchString(file.PHPVersion) || LineOf(file.PHPVersion) != line || cliFile != filepath.Base(cliFile) || strings.HasPrefix(cliFile, ".") {
		return Build{}, fmt.Errorf("StaticPHP's index lists an unexpected build of PHP %s: version %q, file %q", line, file.PHPVersion, cliFile)
	}
	return Build{
		Set: set, Line: line, Version: file.PHPVersion,
		File: cliFile, URL: m.url(set, cliFile), SHA256: strings.ToLower(artifact.CLI.SHA256), Size: artifact.CLI.Size,
		Extensions: buildExtensions(file.BuildCommand),
	}, nil
}

// Install puts b in place from a verified cached archive or a checked download, then removes the
// line's older patches in the set. progress, when set, gets the partial file's path during a download.
func (m *Manager) Install(ctx context.Context, b Build, progress func(partial string)) (Result, error) {
	r := Result{Build: b, Dir: filepath.Join(m.Dir, b.Set, b.Version)}
	if fsutil.IsFile(filepath.Join(r.Dir, "php")) {
		r.Current = true
		return r, nil
	}
	cached := filepath.Join(m.Cache, b.Set, b.File)
	if sum, err := fsutil.HashFile(cached, sha256.New()); err == nil && sum == b.SHA256 {
		r.Cached = true
	} else if err := m.download(ctx, b, cached, progress); err != nil {
		return r, err
	}
	if err := m.unpack(ctx, cached, r.Dir); err != nil {
		return r, err
	}
	removed, err := m.remove(b.Set, b.Line, b.Version)
	for _, old := range removed {
		r.Removed = append(r.Removed, old.Version)
	}
	return r, err
}

// download writes b's archive to the cache path only when its checksum matches.
func (m *Manager) download(ctx context.Context, b Build, cached string, progress func(partial string)) error {
	if err := os.MkdirAll(filepath.Dir(cached), 0o755); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(cached), ".download-*")
	if err != nil {
		return err
	}
	file := temp.Name()
	_ = temp.Close()
	defer func() { _ = os.Remove(file) }()
	if progress != nil {
		progress(transport.PartialPath(file))
	}
	if _, err := m.HTTP.Copy(ctx, b.URL, file, transport.Options{NoAuthRetry: true}); err != nil {
		return err
	}
	got, err := fsutil.HashFile(file, sha256.New())
	if err != nil {
		return err
	}
	if got != b.SHA256 {
		return &ChecksumError{File: b.File, Want: b.SHA256, Got: got}
	}
	return os.Rename(file, cached)
}

// unpack extracts the archive into a temporary folder next to dir and renames it into place, so a
// failed unpack leaves no build behind.
func (m *Manager) unpack(ctx context.Context, file, dir string) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	temp, err := os.MkdirTemp(filepath.Dir(dir), ".unpack-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(temp) }()
	if err := archive.Extract(ctx, archive.Request{Package: filepath.Base(file), Type: "tar", File: file, Dir: temp, Limits: archive.DefaultLimits}); err != nil {
		return err
	}
	if info, err := os.Lstat(filepath.Join(temp, "php")); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("%s has no php binary", filepath.Base(file))
	}
	for _, path := range []string{temp, filepath.Join(temp, "php")} {
		if err := os.Chmod(path, 0o755); err != nil {
			return err
		}
	}
	return os.Rename(temp, dir)
}

// Installed lists the builds on disk, newest line first, then by set.
func (m *Manager) Installed() ([]Installed, error) {
	var builds []Installed
	for _, set := range Sets {
		entries, err := os.ReadDir(filepath.Join(m.Dir, set))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			dir := filepath.Join(m.Dir, set, entry.Name())
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") || !fsutil.IsFile(filepath.Join(dir, "php")) {
				continue
			}
			builds = append(builds, Installed{Set: set, Line: LineOf(entry.Name()), Version: entry.Name(), Dir: dir})
		}
	}
	slices.SortStableFunc(builds, func(a, b Installed) int {
		if c := CompareVersions(b.Version, a.Version); c != 0 {
			return c
		}
		return slices.Index(Sets, a.Set) - slices.Index(Sets, b.Set)
	})
	return builds, nil
}

// Uninstall removes line's builds in set, or in every set when set is empty.
func (m *Manager) Uninstall(line, set string) ([]Installed, error) {
	return m.remove(set, line, "")
}

// remove deletes line's builds in set (every set when empty) except the patch keep.
func (m *Manager) remove(set, line, keep string) ([]Installed, error) {
	builds, err := m.Installed()
	if err != nil {
		return nil, err
	}
	var removed []Installed
	for _, b := range builds {
		if b.Line != line || b.Version == keep || (set != "" && b.Set != set) {
			continue
		}
		if err := os.RemoveAll(b.Dir); err != nil {
			return removed, err
		}
		removed = append(removed, b)
	}
	return removed, nil
}

// LineOf is the minor line of a patch version: 8.3 for 8.3.37.
func LineOf(patch string) string {
	parts := strings.SplitN(patch, ".", 3)
	if len(parts) < 2 {
		return patch
	}
	return parts[0] + "." + parts[1]
}

func (m *Manager) versions(ctx context.Context, set string) (versionsFile, error) {
	var versions versionsFile
	err := m.getJSON(ctx, m.url(set, "versions.json"), &versions)
	return versions, err
}

func (m *Manager) url(set, name string) string {
	return strings.TrimRight(m.Index, "/") + "/" + set + "/" + name
}

func (m *Manager) getJSON(ctx context.Context, url string, into any) error {
	response, err := m.HTTP.Get(ctx, url, transport.Options{NoAuthRetry: true, MaxFileSize: 1 << 20})
	if err != nil {
		return err
	}
	if err := json.Unmarshal(response.Body, into); err != nil {
		return fmt.Errorf("reading %s: %w", url, err)
	}
	return nil
}

// buildExtensions reads the quoted extension list of StaticPHP's build command.
func buildExtensions(command string) []string {
	parts := strings.Split(command, `"`)
	if len(parts) < 3 {
		return nil
	}
	extensions := strings.Split(parts[1], ",")
	slices.Sort(extensions)
	return extensions
}

func sortedLines(latest map[string]string) []string {
	lines := make([]string, 0, len(latest))
	for line := range latest {
		lines = append(lines, line)
	}
	slices.SortFunc(lines, CompareVersions)
	return lines
}

// CompareVersions orders dotted numeric versions such as 8.3.37, number by number.
func CompareVersions(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(as), len(bs)) {
		var x, y int
		if i < len(as) {
			x, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			y, _ = strconv.Atoi(bs[i])
		}
		if x != y {
			return x - y
		}
	}
	return 0
}
