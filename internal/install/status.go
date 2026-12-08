package install

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/ui"
)

// ReportsChanges is whether the package's downloader is a ChangeReportInterface: the VCS types, path
// and the archive types.
func (m *Manager) ReportsChanges(pkg packages.Interface) bool {
	if isSource(pkg) {
		return m.source(kindOf(pkg)) != nil
	}
	return kindOf(pkg) != ""
}

// VcsCapable is whether the package's downloader is a VcsCapableDownloaderInterface, whose checkout
// status reads with a version guess: VCS sources and path packages.
func (m *Manager) VcsCapable(pkg packages.Interface) bool {
	if isSource(pkg) {
		return m.source(kindOf(pkg)) != nil
	}
	return kindOf(pkg) == "path"
}

// IsPathSymlink is status's check for a path package linked to its source, which is no change.
func IsPathSymlink(pkg packages.Interface, path string) bool {
	if kindOf(pkg) != "path" {
		return false
	}
	if options := pkg.Data().TransportOptions; options != nil {
		if symlink, ok := options.GetString("symlink"); ok && symlink == false {
			return false
		}
	}
	url, err := distURL(pkg)
	if err != nil {
		return false
	}
	target, ok := fsutil.Realpath(path)
	source, sourceOK := fsutil.Realpath(url)
	return ok && sourceOK && target == source
}

// LocalChanges is getLocalChanges: git's modified files, or the files that differ from a fresh install,
// "" without changes. A failed comparison is reported in Composer's words unless debug wants the error.
func (m *Manager) LocalChanges(pkg packages.Interface, path string, debug bool) (string, error) {
	var changes string
	var err error
	if isSource(pkg) {
		return m.source(kindOf(pkg)).LocalChanges(m.context(), path)
	}
	switch kindOf(pkg) {
	case "path":
		changes, err = m.pathChanges(pkg, path)
	default:
		changes, err = m.distChanges(pkg, path)
	}
	if err != nil {
		if debug {
			return "", err
		}
		return "Failed to detect changes: [RuntimeException] " + err.Error(), nil
	}
	return changes, nil
}

// UnpushedChanges is getUnpushedChanges for a git source, "" for anything else.
func (m *Manager) UnpushedChanges(pkg packages.Interface, path string) (string, error) {
	if kindOf(pkg) != "git" {
		return "", nil
	}
	return m.Git.UnpushedChanges(m.context(), path)
}

// distChanges compares the install path with the package's store entry, fetching the dist first when
// the store lacks it, as FileDownloader downloads it again.
func (m *Manager) distChanges(pkg packages.Interface, path string) (string, error) {
	if m.Store == nil || m.Dists == nil {
		return "", fmt.Errorf("dist installs are not configured")
	}
	// FileDownloader downloads it again with a NullIO.
	out := m.Dists.Out
	m.Dists.Out = silent{}
	defer func() { m.Dists.Out = out }()
	entry, _, err := m.Dists.Fetch(m.context(), m.Store, distOf(pkg), m.integrityOf(pkg))
	if err != nil {
		return "", err
	}
	return entry.LocalChanges(path)
}

// silent drops a download's messages.
type silent struct{}

func (silent) WriteErrorAt(ui.Verbosity, string) {}

// pathChanges compares the install path with a fresh mirror of the source. A link to the source itself
// has none.
func (m *Manager) pathChanges(pkg packages.Interface, path string) (string, error) {
	url, err := distURL(pkg)
	if err != nil {
		return "", err
	}
	source, ok := fsutil.Realpath(url)
	if !ok || !fsutil.IsDir(source) {
		return "", fmt.Errorf("Source path %q is not found for package %s", url, pkg.Name())
	}
	if target, ok := fsutil.Realpath(path); ok && target == source {
		return "", nil
	}
	compare := trimTrailingSlash(path) + "_compare"
	if err := os.RemoveAll(compare); err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(compare) }()
	if err := mirror(fsutil.NormalizePath(source), compare); err != nil {
		return "", err
	}
	return comparedChanges(compare, path)
}

// comparedChanges is Comparer::doCompare and getChangedAsString: files whose content or link target
// changed, then removed and added ones. Empty files and directories do not count.
func comparedChanges(source, update string) (string, error) {
	before, err := treeHashes(source)
	if err != nil {
		return "", err
	}
	after, err := treeHashes(update)
	if err != nil {
		return "", err
	}
	var changed, removed, added []string
	for name, hash := range before {
		have, ok := after[name]
		switch {
		case !ok:
			removed = append(removed, name)
		case have != hash:
			changed = append(changed, name)
		}
	}
	for name := range after {
		if _, ok := before[name]; !ok {
			added = append(added, name)
		}
	}
	var items []string
	for _, section := range [][]string{changed, removed, added} {
		slices.Sort(section)
		for _, name := range section {
			items = append(items, "./"+name)
		}
	}
	return strings.Join(items, "\r\n\r\n"), nil
}

// treeHashes maps each link and nonempty file under dir to its target or content hash.
func treeHashes(dir string) (map[string]string, error) {
	hashes := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			hashes[rel] = "link:" + target
			return err
		case d.IsDir() || !d.Type().IsRegular():
			return nil
		}
		data, err := os.ReadFile(p) // #nosec G304 G122 -- a file of an installed package.
		if err != nil || len(data) == 0 {
			return err
		}
		hashes[rel] = fmt.Sprintf("%x", sha256.Sum256(data))
		return nil
	})
	return hashes, err
}
