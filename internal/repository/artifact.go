package repository

import (
	"crypto/sha1" // #nosec G505 -- Composer's dist shasum is SHA-1.
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

var archiveName = regexp.MustCompile(`^[^\n]+\.(?:[zZ][iI][pP]|[tT][aA][rR]|[gG][zZ]|[tT][gG][zZ])\n?$`)

// Artifact is ArtifactRepository: packages read from the zip and tar archives under a directory.
//
// Directories are scanned in sorted order, where Composer follows the filesystem's order.
type Artifact struct {
	Array

	lookup     string
	repoConfig *phpjson.Array
	io         transport.IO
}

// NewArtifact configures an artifact repository; environ expands a leading ~ or variables in its url.
func NewArtifact(repoConfig *phpjson.Array, io transport.IO, environ []string) (*Artifact, error) {
	env := composerconfig.Env(func(name string) (string, bool) { return gitutil.LookupEnv(environ, name) })
	lookup, err := env.ExpandPath(phpjson.ToString(get(repoConfig, "url")))
	if err != nil {
		return nil, err
	}
	r := &Artifact{lookup: lookup, repoConfig: repoConfig, io: io}
	r.owner, r.load = r, r.initialize
	return r, nil
}

// Name is "artifact repo (<directory>)".
func (r *Artifact) Name() string { return "artifact repo (" + r.lookup + ")" }

// Config is the repository's configuration.
func (r *Artifact) Config() *phpjson.Array { return r.repoConfig }

func (r *Artifact) initialize() error {
	return r.scanDirectory(r.lookup, true)
}

// scanDirectory walks path as RecursiveDirectoryIterator does with FOLLOW_SYMLINKS.
func (r *Artifact) scanDirectory(path string, top bool) error {
	entries, err := os.ReadDir(path)
	if err != nil {
		return directoryError(path, err)
	}
	if top && len(path) > 1 && os.IsPathSeparator(path[len(path)-1]) {
		path = path[:len(path)-1]
	}
	for _, entry := range entries {
		pathname := path + string(filepath.Separator) + entry.Name()
		info, err := os.Stat(pathname)
		if err == nil && info.IsDir() {
			if err := r.scanDirectory(pathname, false); err != nil {
				return err
			}
			continue
		}
		if !archiveName.MatchString(pathname) || err != nil || !info.Mode().IsRegular() {
			continue
		}
		pkg, err := r.composerInformation(pathname)
		if err != nil {
			return err
		}
		if pkg == nil {
			r.io.WriteErrorAt(ui.Verbose, "File <comment>"+entry.Name()+"</comment> doesn't seem to hold a package")
			continue
		}
		r.io.WriteErrorAt(ui.Verbose, fmt.Sprintf("Found package <info>%s</info> (<comment>%s</comment>) in file <info>%s</info>",
			pkg.Name(), pkg.PrettyVersion(), entry.Name()))
		if err := r.AddPackage(pkg); err != nil {
			return err
		}
	}
	return nil
}

// directoryError is the message PHP's directory iterator throws for a directory it cannot open.
func directoryError(path string, err error) error {
	reason := err.Error()
	var errno syscall.Errno
	if errors.As(err, &errno) {
		reason = errno.Error()
	}
	if reason != "" {
		reason = strings.ToUpper(reason[:1]) + reason[1:]
	}
	return errors.New("RecursiveDirectoryIterator::__construct(" + path + "): Failed to open directory: " + reason)
}

func (r *Artifact) composerInformation(pathname string) (packages.Interface, error) {
	extension := ""
	if dot := strings.LastIndexByte(filepath.Base(pathname), '.'); dot >= 0 {
		extension = filepath.Base(pathname)[dot+1:]
	}
	var fileType string
	var json *string
	var err error
	switch extension {
	case "gz", "tar", "tgz":
		fileType = "tar"
		json, err = tarComposerJSON(pathname)
	case "zip":
		fileType = "zip"
		json, err = zipComposerJSON(pathname)
	default:
		return nil, errors.New(`Files with "` + extension + `" extensions aren't supported. Only ZIP and TAR/TAR.GZ/TGZ archives are supported.`)
	}
	if err != nil {
		r.io.WriteErrorAt(ui.Verbose, "Failed loading package "+pathname+": "+err.Error())
	}
	if json == nil {
		return nil, nil
	}

	parsed, err := jsonfile.ParseJSON(*json, pathname+"#composer.json")
	if err != nil {
		return nil, err
	}
	config, ok := parsed.(*phpjson.Array)
	if parsed == nil {
		config = phpjson.NewObject()
	} else if !ok {
		return nil, errors.New("Failed loading package in " + pathname + ": the composer.json is not an object")
	}
	config.DeleteString("published-time")
	shasum, err := fileSHA1(pathname)
	if err != nil {
		return nil, err
	}
	dist := phpjson.NewObject()
	dist.SetString("type", fileType)
	dist.SetString("url", strings.ReplaceAll(pathname, `\`, "/"))
	dist.SetString("shasum", shasum)
	config.SetString("dist", dist)
	pkg, err := (packages.Loader{}).Load(config, packages.KindComplete)
	if err != nil {
		return nil, &LoadError{Message: "Failed loading package in " + pathname + ": " + err.Error(), Err: err}
	}
	return pkg, nil
}

func fileSHA1(path string) (string, error) {
	file, err := os.Open(path) // #nosec G304 -- an archive inside the configured artifact directory.
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	hash := sha1.New() // #nosec G401 -- Composer's dist shasum.
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
