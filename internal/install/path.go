package install

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/WendellAdriel/pico/internal/exclude"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/ui"
)

type strategy int

const (
	symlinkStrategy strategy = iota
	mirrorStrategy
)

// pathDownloader is Composer's PathDownloader. Path packages link or copy a local directory and never enter
// the store. Writes go to a staging path, while links and checks use the final path.
type pathDownloader struct {
	io     *ui.IO
	cwd    string
	getenv func(string) (string, bool)
}

func distURL(pkg packages.Interface) (string, error) {
	if url := pkg.Data().DistURL; url != nil {
		return *url, nil
	}
	return "", fmt.Errorf("The package %s has no dist url configured, cannot install.", pkg.PrettyName())
}

// realpath is PHP's realpath: false for a missing path.
func realpath(path string) (string, bool) {
	return fsutil.Realpath(path)
}

// check is PathDownloader::download: the source must exist and must not contain the install path.
func (d *pathDownloader) check(pkg packages.Interface, path string) error {
	url, err := distURL(pkg)
	if err != nil {
		return err
	}
	realURL, ok := realpath(url)
	if !ok || !fsutil.IsDir(realURL) {
		return fmt.Errorf("Source path %q is not found for package %s", url, pkg.Name())
	}
	realPath, _ := realpath(trimTrailingSlash(path))
	if realPath == realURL {
		return nil
	}
	sep := string(filepath.Separator)
	if strings.HasPrefix(realPath+sep, realURL+sep) {
		return fmt.Errorf("Package %s cannot install to %q inside its source at %q", pkg.Name(), realPath, realURL)
	}
	return nil
}

// present reports that the install path already is the source, which install then leaves alone.
func (d *pathDownloader) present(pkg packages.Interface, path string) bool {
	url, err := distURL(pkg)
	if err != nil {
		return false
	}
	realURL, ok := realpath(url)
	realPath, found := realpath(trimTrailingSlash(path))
	return ok && found && realPath == realURL
}

// install is PathDownloader::install with the result written to stage instead of path. A drawn command gets
// the operation as one event once the package is in place, since the view shows it as a panel row.
func (d *pathDownloader) install(pkg packages.Interface, path, stage string, output bool) error {
	drawn := output && d.io.View != nil
	appendix, err := d.place(pkg, path, stage, output, drawn)
	if err == nil && drawn {
		d.io.Emit(operationEvent(resolve.InstallOperation{Package: pkg}, appendix))
	}
	return err
}

// place links or mirrors the package and returns the appendix of Composer's line, which it writes as it goes
// unless the command is drawn.
func (d *pathDownloader) place(pkg packages.Interface, path, stage string, output, drawn bool) (string, error) {
	text := output && !drawn
	path = trimTrailingSlash(path)
	url, err := distURL(pkg)
	if err != nil {
		return "", err
	}
	realURL, ok := realpath(url)
	if !ok {
		return "", fmt.Errorf("Failed to realpath %s", url)
	}
	if d.present(pkg, path) {
		appendix, _ := d.appendix(pkg, path)
		if text {
			d.io.WriteError("  - " + resolve.InstallOperation{Package: pkg}.Show(false) + appendix)
		}
		return appendix, nil
	}
	relative, current, allowed, err := d.strategies(pkg)
	if err != nil {
		return "", err
	}
	if text {
		d.io.WriteErrorInline("  - " + resolve.InstallOperation{Package: pkg}.Show(false) + ": ")
	}
	appendix := ""
	fallback := false
	if current == symlinkStrategy {
		var linkErr error
		appendix, linkErr = d.link(url, realURL, path, stage, relative, text)
		if linkErr != nil {
			if !allowed[mirrorStrategy] {
				return "", fmt.Errorf("Symlink from %q to %q failed!", realURL, path)
			}
			if text {
				d.io.WriteError("")
			}
			if output {
				ui.Report(d.io, ui.Normal, ui.Note("    <error>Symlink failed, fallback to use mirroring!</error>", "Can't symlink, copying instead"))
			}
			current, fallback = mirrorStrategy, true
		}
	}
	if current == mirrorStrategy {
		appendix = ": Mirroring from " + url
		if text {
			indent := ""
			if fallback {
				indent = "    "
			}
			d.io.WriteErrorInline(indent + "Mirroring from " + url)
		}
		if err := mirror(fsutil.NormalizePath(realURL), stage); err != nil {
			return "", err
		}
	}
	if text {
		d.io.WriteError("")
	}
	return appendix, nil
}

// link symlinks the package, or makes a junction on Windows, and returns the appendix naming how.
func (d *pathDownloader) link(url, realURL, path, stage string, relative, text bool) (string, error) {
	if runtime.GOOS == "windows" {
		if text {
			d.io.WriteErrorInline("Junctioning from " + url)
		}
		return ": Junctioning from " + url, createJunction(realURL, stage)
	}
	path = strings.TrimRight(path, "/")
	if text {
		d.io.WriteErrorInline("Symlinking from " + url)
	}
	appendix := ": Symlinking from " + url
	target := realURL + "/"
	if relative {
		absolute := path
		if !fsutil.IsAbsolutePath(absolute) {
			absolute = d.cwd + string(filepath.Separator) + path
		}
		target = fsutil.FindShortestPath(absolute, realURL, false, true) + "/"
	}
	if err := os.MkdirAll(filepath.Dir(stage), 0o777); err != nil {
		return appendix, err
	}
	return appendix, os.Symlink(target, stage)
}

// remove is PathDownloader::remove. A source installed in place stays, and a junction is unlinked
// without touching the source.
func (d *pathDownloader) remove(pkg packages.Interface, path string, output bool) error {
	path = trimTrailingSlash(path)
	if isJunction(path) {
		if output {
			d.showRemoval(pkg, ", source is still present in "+path)
		}
		if err := removeJunction(path); err != nil {
			ui.Report(d.io, ui.Normal, ui.Warning("    <warning>Could not remove junction at "+path+" - is another process locking it?</warning>",
				"Can't remove a junction", ui.Escape(path+" may be locked by another process.")))
			return fmt.Errorf("Could not reliably remove junction for package %s", pkg.Name())
		}
		return nil
	}
	url := pkg.Data().DistURL
	if url == nil {
		return fmt.Errorf("The package %s has no dist url configured, cannot remove.", pkg.PrettyName())
	}
	if fsutil.NormalizePath(d.absolute(path)) == fsutil.NormalizePath(d.absolute(*url)) {
		if output {
			d.showRemoval(pkg, ", source is still present in "+path)
		}
		return nil
	}
	if output {
		d.showRemoval(pkg, "")
	}
	return removePath(path)
}

// showRemoval reports a removal as Composer's line, or as an event that a drawn command shows as a row.
func (d *pathDownloader) showRemoval(pkg packages.Interface, appendix string) {
	event := operationEvent(resolve.UninstallOperation{Package: pkg}, appendix)
	if d.io.View != nil {
		d.io.Emit(event)
		return
	}
	d.io.WriteError(event.Text)
}

func (d *pathDownloader) absolute(path string) string {
	if fsutil.IsAbsolutePath(path) {
		return path
	}
	return d.cwd + "/" + path
}

// appendix is getInstallOperationAppendix: how the package arrives, for update lines.
func (d *pathDownloader) appendix(pkg packages.Interface, path string) (string, error) {
	url, err := distURL(pkg)
	if err != nil {
		return "", err
	}
	if _, ok := realpath(url); !ok {
		return "", fmt.Errorf("Failed to realpath %s", url)
	}
	if d.present(pkg, path) {
		return ": Source already present", nil
	}
	_, current, _, err := d.strategies(pkg)
	switch {
	case err != nil:
		return "", err
	case current == mirrorStrategy:
		return ": Mirroring from " + url, nil
	case runtime.GOOS == "windows":
		return ": Junctioning from " + url, nil
	}
	return ": Symlinking from " + url, nil
}

// strategies is computeAllowedStrategies, plus the relative transport option, which defaults to true.
func (d *pathDownloader) strategies(pkg packages.Interface) (relative bool, current strategy, allowed map[strategy]bool, err error) {
	relative, current = true, symlinkStrategy
	allowed = map[strategy]bool{symlinkStrategy: true, mirrorStrategy: true}
	if value, ok := d.getenv("COMPOSER_MIRROR_PATH_REPOS"); ok && value != "" && value != "0" {
		current = mirrorStrategy
	}
	if options := pkg.Data().TransportOptions; options != nil {
		if value, ok := options.GetString("relative"); ok {
			relative = value == true
		}
		switch value, _ := options.GetString("symlink"); value {
		case true:
			current, allowed = symlinkStrategy, map[strategy]bool{symlinkStrategy: true}
		case false:
			current, allowed = mirrorStrategy, map[strategy]bool{mirrorStrategy: true}
		}
	}
	return relative, current, allowed, nil
}

// mirror copies what ArchivableFilesFinder keeps, as Symfony's Filesystem::mirror does: links keep their
// target, files keep their mode less the umask and their modification time.
func mirror(source, target string) error {
	files, err := exclude.Files(source)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(target, 0o777); err != nil {
		return err
	}
	for _, rel := range files {
		from, to := filepath.Join(source, rel), filepath.Join(target, rel)
		info, err := os.Lstat(from)
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			err = mirrorLink(from, to)
		case info.IsDir():
			err = os.MkdirAll(to, 0o777)
		default:
			err = copyFile(from, to, info)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func mirrorLink(from, to string) error {
	target, err := os.Readlink(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o777); err != nil {
		return err
	}
	return os.Symlink(target, to)
}

func copyFile(from, to string, info os.FileInfo) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o777); err != nil {
		return err
	}
	src, err := os.Open(from) // #nosec G304 -- a path repository's own files.
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666) // #nosec G304 -- inside vendor.
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return err
	}
	if err := dst.Close(); err != nil {
		return err
	}
	if err := os.Chmod(to, info.Mode().Perm()&^fsutil.Umask()); err != nil {
		return err
	}
	return os.Chtimes(to, info.ModTime(), info.ModTime())
}

func trimTrailingSlash(path string) string {
	trimmed := strings.TrimRight(path, `/\`)
	if trimmed == "" {
		return path
	}
	return trimmed
}

// removePath deletes a directory tree, or only the link when path is a link.
func removePath(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || isJunction(path) {
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("Could not completely delete %s, aborting.", path)
		}
		return nil
	}
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("Could not completely delete %s, aborting.", path)
	}
	return nil
}
