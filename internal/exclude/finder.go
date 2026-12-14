package exclude

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
)

// vcsDirs are the directories Symfony Finder's ignoreVCS skips at any depth.
var vcsDirs = map[string]bool{".svn": true, "_svn": true, "CVS": true, "_darcs": true, ".arch-params": true, ".monotone": true, ".bzr": true, ".git": true, ".hg": true}

// linkedVCSPath matches a path inside one of vcsDirs, as ArchivableFilesFinder checks a link's target.
var linkedVCSPath = lazyregexp.New(`/(?:\.svn|_svn|CVS|_darcs|\.arch-params|\.monotone|\.bzr|\.git|\.hg)(?:/|$)`)

// Files lists what Composer's ArchivableFilesFinder keeps under source with no archive excludes, as paths
// relative to source: files and links not excluded by .gitattributes, and directories only when empty.
// Links resolving outside source are left out, and linked directories are not walked.
func Files(source string) ([]string, error) {
	kept, _, err := ArchiveFiles(source, nil, false)
	return kept, err
}

// ArchiveFiles is ArchivableFilesFinder: what Files keeps, with composer.json's archive excludes applied
// after .gitattributes, or with neither when ignoreFilters is set. excluded counts the files left out,
// outside version control folders.
func ArchiveFiles(source string, excludes []string, ignoreFilters bool) (kept []string, excluded int, err error) {
	real, err := filepath.EvalSymlinks(source)
	if err != nil {
		return nil, 0, err
	}
	if real, err = filepath.Abs(real); err != nil {
		return nil, 0, err
	}
	sources := fsutil.NormalizePath(real)
	var filters []*Filter
	if !ignoreFilters {
		git, err := GitFilter(real)
		if err != nil {
			return nil, 0, err
		}
		filters = []*Filter{git, ComposerFilter(excludes)}
	}
	err = filepath.WalkDir(real, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == real {
			return nil
		}
		info, statErr := os.Stat(path)
		isDir := statErr == nil && info.IsDir()
		if isDir && vcsDirs[entry.Name()] {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		switch {
		case keep(path, entry, isDir, sources, filters):
			rel, _ := filepath.Rel(real, path)
			kept = append(kept, rel)
		case !isDir:
			excluded++
		}
		return nil
	})
	sort.Strings(kept)
	return kept, excluded, err
}

func keep(path string, entry fs.DirEntry, isDir bool, sources string, filters []*Filter) bool {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	resolved = fsutil.NormalizePath(resolved)
	link := entry.Type()&fs.ModeSymlink != 0
	// With the separator, so a link into sources-other is not taken for one into sources (167aa37f2).
	if link && !strings.HasPrefix(resolved+"/", sources+"/") {
		return false
	}
	relative := strings.TrimPrefix(resolved, sources)
	// The walk never enters VCS directories, and a link must not bring their files, such as .git/config, in.
	if link && linkedVCSPath.MatchString(relative) {
		return false
	}
	excluded := false
	for _, filter := range filters {
		excluded = filter.Exclude(relative, excluded)
	}
	if excluded {
		return false
	}
	if !isDir {
		return true
	}
	entries, err := os.ReadDir(path)
	return err == nil && len(entries) == 0
}
