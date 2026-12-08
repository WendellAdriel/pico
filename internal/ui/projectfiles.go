package ui

import (
	"strings"
	"sync/atomic"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/manifestname"
)

// ProjectFiles are the manifest and lock file names a project uses, as Pico's cards and descriptions name them.
type ProjectFiles struct {
	Manifest, Lock string
}

// defaultProjectFiles are what a new Pico project starts with, named when there is no project.
var defaultProjectFiles = ProjectFiles{Manifest: manifestname.DefaultYAML, Lock: manifestname.PicoLock}

var projectFiles atomic.Pointer[ProjectFiles]

// SetProjectFiles records the current project's file names. The CLI calls it before a command runs.
func SetProjectFiles(files ProjectFiles) {
	projectFiles.Store(&files)
}

func currentProjectFiles() ProjectFiles {
	if files := projectFiles.Load(); files != nil {
		return *files
	}
	return defaultProjectFiles
}

// ManifestName is the project's manifest: pico.yaml, composer.json, or the file COMPOSER names.
func ManifestName() string {
	return currentProjectFiles().Manifest
}

// LockName is the project's lock file: composer.lock when the project writes one, pico.lock otherwise.
func LockName() string {
	return currentProjectFiles().Lock
}

// projectFileMention matches composer.json or composer.lock and a following " of", which marks a dependency's file.
var projectFileMention = lazyregexp.New(`\bcomposer\.(json|lock)\b( of)?`)

// NameProjectFiles rewrites Composer's mentions of composer.json and composer.lock to the project's file
// names, for Composer texts that Pico shows on a terminal. "composer.json of" a dependency keeps its name.
func NameProjectFiles(text string) string {
	if !strings.Contains(text, "composer.") {
		return text
	}
	return projectFileMention.ReplaceAllStringFunc(text, func(match string) string {
		switch {
		case strings.HasSuffix(match, " of"):
			return match
		case strings.HasPrefix(match, "composer.lock"):
			return LockName()
		default:
			return ManifestName()
		}
	})
}
