package repository

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"runtime"
	"sort"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
)

var (
	metadataName = lazyregexp.New(`^(?:\._[^\n]*|\.DS_Store|__MACOSX|\.AppleDouble|\.fseventsd|\.Spotlight-V100|\.Trashes|` +
		`[tT][hH][uU][mM][bB][sS]\.[dD][bB]|[dD][eE][sS][kK][tT][oO][pP]\.[iI][nN][iI])\n?$`)
	errNoComposerJSON = errors.New("No composer.json found either at the top level or within the topmost directory")
)

// isMetadataPath is Platform::isMetadataPath: OS and editor metadata such as __MACOSX or .DS_Store.
func isMetadataPath(name string) bool {
	top, _, _ := strings.Cut(strings.TrimLeft(strings.ReplaceAll(name, `\`, "/"), "/"), "/")
	return metadataName.MatchString(top)
}

func tooManyTopLevel(paths []string) error {
	return errors.New("Archive has more than one top level directories, and no composer.json was found on the top level, " +
		"so it's an invalid archive. Top level paths found were: " + strings.Join(paths, ","))
}

// zipComposerJSON is Zip::getComposerJson. A nil result means the archive holds no readable composer.json.
func zipComposerJSON(path string) (*string, error) {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return nil, nil
	}
	defer func() { _ = archive.Close() }()
	if len(archive.File) == 0 {
		return nil, nil
	}
	file, err := locateZipFile(archive.File, "composer.json")
	if err != nil {
		return nil, err
	}
	content, ok := readZipFile(file)
	if !ok {
		return nil, nil
	}
	return &content, nil
}

func locateZipFile(files []*zip.File, filename string) (*zip.File, error) {
	if file := zipFileNamed(files, filename); file != nil {
		return file, nil
	}
	var topLevel []string
	add := func(path string) error {
		for _, p := range topLevel {
			if p == path {
				return nil
			}
		}
		topLevel = append(topLevel, path)
		if len(topLevel) > 1 {
			return tooManyTopLevel(topLevel)
		}
		return nil
	}
	for _, file := range files {
		if isMetadataPath(file.Name) {
			continue
		}
		dir := phpDirname(file.Name)
		if dir == "." {
			if err := add(file.Name); err != nil {
				return nil, err
			}
			continue
		}
		if !strings.ContainsAny(dir, `\/`) {
			if err := add(dir + "/"); err != nil {
				return nil, err
			}
		}
	}
	if len(topLevel) > 0 {
		if file := zipFileNamed(files, topLevel[0]+filename); file != nil {
			return file, nil
		}
	}
	return nil, errNoComposerJSON
}

// zipFileNamed is ZipArchive::locateName followed by the getFromIndex check: a readable entry named name.
func zipFileNamed(files []*zip.File, name string) *zip.File {
	for _, file := range files {
		if file.Name == name {
			if _, ok := readZipFile(file); ok {
				return file
			}
			return nil
		}
	}
	return nil
}

func readZipFile(file *zip.File) (string, bool) {
	reader, err := file.Open()
	if err != nil {
		return "", false
	}
	defer func() { _ = reader.Close() }()
	data, err := io.ReadAll(reader)
	return string(data), err == nil
}

// phpDirname is PHP's dirname with one level, which on Windows also splits at backslashes.
func phpDirname(path string) string {
	isSep := func(c byte) bool { return c == '/' || runtime.GOOS == "windows" && c == '\\' }
	if path == "" {
		return ""
	}
	end := len(path)
	for end > 0 && isSep(path[end-1]) {
		end--
	}
	if end == 0 {
		return path[:1]
	}
	for end > 0 && !isSep(path[end-1]) {
		end--
	}
	if end == 0 {
		return "."
	}
	for end > 0 && isSep(path[end-1]) {
		end--
	}
	if end == 0 {
		return path[:1]
	}
	return path[:end]
}

// pharTar is the view PharData gives of a tar archive: entries by stored name, and the root listing.
type pharTar struct {
	files map[string]string
	dirs  map[string]bool
}

// readPharTar reads a tar archive, plain or gzip or bzip2 compressed, as PharData does. Archives
// PharData cannot open return an error.
func readPharTar(path string) (*pharTar, error) {
	file, err := os.Open(path) // #nosec G304 -- an archive inside the configured artifact directory.
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	buffered := bufio.NewReader(file)
	magic, _ := buffered.Peek(4)
	var reader io.Reader = buffered
	switch {
	case bytes.HasPrefix(magic, []byte{0x1f, 0x8b}):
		gz, err := gzip.NewReader(buffered)
		if err != nil {
			return nil, err
		}
		reader = gz
	case bytes.HasPrefix(magic, []byte("BZh")):
		reader = bzip2.NewReader(buffered)
	}
	archive := &pharTar{files: map[string]string{}, dirs: map[string]bool{}}
	counted := &countingReader{r: reader}
	tr := tar.NewReader(counted)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		name := strings.TrimSuffix(header.Name, "/")
		if header.Typeflag == tar.TypeDir {
			archive.dirs[name] = true
			continue
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		archive.files[name] = string(data)
		for dir := phpDirname(name); dir != "." && dir != "/" && dir != ""; dir = phpDirname(dir) {
			archive.dirs[dir] = true
		}
	}
	if counted.n < 512 {
		return nil, errors.New("truncated entry")
	}
	return archive, nil
}

// root lists the top-level entries in PharData's sorted iteration order, with whether each is a directory.
func (p *pharTar) root() ([]string, map[string]bool) {
	isDir := map[string]bool{}
	seen := map[string]bool{}
	var names []string
	add := func(path string, dir bool) {
		top, rest, nested := strings.Cut(path, "/")
		if top == "" || top == "." || top == ".." {
			return
		}
		isDir[top] = isDir[top] || dir || nested && rest != ""
		if !seen[top] {
			seen[top] = true
			names = append(names, top)
		}
	}
	for name := range p.files {
		add(name, false)
	}
	for name := range p.dirs {
		add(name, true)
	}
	sort.Strings(names)
	return names, isDir
}

// content is $phar[$name]->getContent(), with ok false when PharData has no such entry.
func (p *pharTar) content(name string) (string, bool, error) {
	if content, ok := p.files[name]; ok {
		return content, true, nil
	}
	if p.dirs[name] {
		return "", true, errors.New(`Phar error: Cannot retrieve contents, "` + name + `" in phar is a directory`)
	}
	return "", false, nil
}

// tarComposerJSON is Tar::getComposerJson. A nil result means the archive lists no entries.
func tarComposerJSON(path string) (*string, error) {
	archive, err := readPharTar(path)
	if err != nil {
		return nil, err
	}
	names, isDir := archive.root()
	if len(names) == 0 {
		return nil, nil
	}
	if content, found, err := archive.content("composer.json"); found {
		return contentOrError(content, err)
	}
	var topLevel []string
	for _, name := range names {
		if isMetadataPath(name) || !isDir[name] {
			continue
		}
		topLevel = append(topLevel, name)
		if len(topLevel) > 1 {
			return nil, tooManyTopLevel(topLevel)
		}
	}
	if len(topLevel) > 0 {
		if content, found, err := archive.content(topLevel[0] + "/composer.json"); found {
			return contentOrError(content, err)
		}
	}
	return nil, errNoComposerJSON
}

func contentOrError(content string, err error) (*string, error) {
	if err != nil {
		return nil, err
	}
	return &content, nil
}

// countingReader counts the bytes read, so an archive too short for one tar block reads as corrupt.
type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}
