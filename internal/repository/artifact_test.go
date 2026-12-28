package repository

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
)

type archiveEntry struct{ name, content string }

const packageJSON = `{"name":"acme/pkg","version":"1.0.0","published-time":"2020-01-01"}`

// writeZip stores entries in order; a name ending in "/" is a directory entry.
func writeZip(t *testing.T, path string, entries ...archiveEntry) {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, e := range entries {
		f, err := w.Create(e.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(e.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, filepath.Dir(path), map[string]string{filepath.Base(path): buf.String()})
}

// writeTar stores entries in order, gzip compressed when gz is set; a name ending in "/" is a directory.
func writeTar(t *testing.T, path string, gz bool, entries ...archiveEntry) {
	t.Helper()
	var buf bytes.Buffer
	var out = &buf
	var zw *gzip.Writer
	w := tar.NewWriter(out)
	if gz {
		zw = gzip.NewWriter(out)
		w = tar.NewWriter(zw)
	}
	for _, e := range entries {
		header := &tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.content)), Typeflag: tar.TypeReg}
		if strings.HasSuffix(e.name, "/") {
			header.Typeflag, header.Mode = tar.TypeDir, 0o755
		}
		if err := w.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(e.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if zw != nil {
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
	}
	writeFiles(t, filepath.Dir(path), map[string]string{filepath.Base(path): buf.String()})
}

// buildArchives writes every archive shape the lookup rules distinguish into dir.
func buildArchives(t *testing.T, dir string) {
	t.Helper()
	pkg := archiveEntry{"pkg/composer.json", packageJSON}
	shapes := map[string][]archiveEntry{
		"root":      {{"composer.json", packageJSON}},
		"dir":       {{"pkg/", ""}, pkg, {"pkg/src/", ""}},
		"nodir":     {pkg, {"pkg/src/a.php", "<?php"}},
		"readme":    {{"README", "x"}, {"pkg/", ""}, pkg},
		"macosx":    {{"__MACOSX/", ""}, {"__MACOSX/._x", ""}, {".DS_Store", ""}, {"Thumbs.DB", ""}, pkg},
		"two":       {{"pkg/", ""}, pkg, {"other/", ""}, {"other/x", "x"}},
		"deep":      {{"pkg/sub/composer.json", packageJSON}},
		"dotslash":  {{"./", ""}, {"./composer.json", packageJSON}},
		"dirjson":   {{"composer.json/", ""}, pkg},
		"nested":    {{"pkg/", ""}, {"pkg/composer.json/", ""}, {"pkg/composer.json/x", "x"}},
		"emptyname": {{"pkg/", ""}},
	}
	for name, entries := range shapes {
		writeZip(t, filepath.Join(dir, "z_"+name+".zip"), entries...)
		writeTar(t, filepath.Join(dir, "t_"+name+".tar"), false, entries...)
		writeTar(t, filepath.Join(dir, "g_"+name+".tgz"), true, entries...)
	}
	writeTar(t, filepath.Join(dir, "gz_dir.gz"), true, pkg)
	writeZip(t, filepath.Join(dir, "zip_as.tar"), pkg)
	writeTar(t, filepath.Join(dir, "tar_as.zip"), false, pkg)
	writeZip(t, filepath.Join(dir, "z_none.zip"))
	writeFiles(t, dir, map[string]string{
		"junk.zip":      "junk",
		"junk.tar":      "junk",
		"empty.tar":     "",
		"noentries.tar": strings.Repeat("\x00", 1024),
		"plain.gz":      "\x1f\x8b\x08\x00\x00\x00\x00\x00\x00\x03\xcb\xc8\xe4\x02\x00\x7a\x7a\x6f\xed\x03\x00\x00\x00",
	})
}

const archiveScript = `
use Composer\Util\Tar;
use Composer\Util\Zip;
$out = [];
foreach ($input['files'] as $file) {
	try {
		$json = in_array(pathinfo($file, PATHINFO_EXTENSION), ['gz', 'tar', 'tgz'], true) ? Tar::getComposerJson($file) : Zip::getComposerJson($file);
		$out[] = ['json' => $json, 'error' => null];
	} catch (\RuntimeException $e) {
		$out[] = ['json' => null, 'error' => get_class($e) === 'RuntimeException' ? $e->getMessage() : 'php'];
	} catch (\Exception $e) {
		$out[] = ['json' => null, 'error' => 'php'];
	}
}
echo json_encode($out);
`

func TestArchiveComposerJSONMatchesComposer(t *testing.T) {
	dir := t.TempDir()
	buildArchives(t, dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, e := range entries {
		files = append(files, filepath.Join(dir, e.Name()))
	}
	var want []struct {
		JSON  *string `json:"json"`
		Error *string `json:"error"`
	}
	testphp.Composer(t, archiveScript, map[string]any{"files": files}, &want)
	for i, file := range files {
		var json *string
		var err error
		if strings.HasSuffix(file, ".zip") {
			json, err = zipComposerJSON(file)
		} else {
			json, err = tarComposerJSON(file)
		}
		got := ""
		if err != nil {
			got = "error"
		}
		expected := ""
		if want[i].Error != nil {
			expected = "error"
			if *want[i].Error != "php" && err != nil && err.Error() != *want[i].Error {
				t.Errorf("%s: error %q, Composer %q", filepath.Base(file), err, *want[i].Error)
			}
		}
		if got != expected || (json == nil) != (want[i].JSON == nil) || json != nil && *json != *want[i].JSON {
			t.Errorf("%s: json %v error %v, Composer json %v error %v", filepath.Base(file), phpjson.Nullable(json), err, phpjson.Nullable(want[i].JSON), phpjson.Nullable(want[i].Error))
		}
	}
}

const artifactScript = `
use Composer\IO\NullIO;
use Composer\Package\Dumper\ArrayDumper;
use Composer\Repository\ArtifactRepository;
$dumper = new ArrayDumper();
$url = $input['url'];
	$result = ['name' => '', 'packages' => [], 'error' => '', 'previous' => ''];
	try {
		$repo = new ArtifactRepository(['type' => 'artifact', 'url' => $url], new NullIO());
		foreach ($repo->getPackages() as $p) {
			$result['packages'][] = $p->getName().' '.$p->getVersion().' '.json_encode($dumper->dump($p), JSON_UNESCAPED_SLASHES);
		}
		sort($result['packages']);
		$result['name'] = $repo->getRepoName();
	} catch (\Exception $e) {
		$result['error'] = $e->getMessage();
		$result['previous'] = $e->getPrevious() ? $e->getPrevious()->getMessage() : '';
	}
echo json_encode($result);
`

func TestArtifactRepositoryMatchesComposer(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(base, "main")
	buildArchives(t, main)
	writeZip(t, filepath.Join(main, "sub", "deeper", "x.zip"), archiveEntry{"composer.json", `{"name":"acme/deep","version":"2.0.0"}`})
	writeZip(t, filepath.Join(main, "d.zip", "inner.zip"), archiveEntry{"composer.json", `{"name":"acme/inner","version":"3.0.0"}`})
	writeZip(t, filepath.Join(main, ".hidden.zip"), archiveEntry{"composer.json", `{"name":"acme/hidden","version":"4.0.0"}`})
	writeFiles(t, main, map[string]string{"notes.txt": "x", "archive.rar": "x"})
	linked := filepath.Join(base, "linked")
	writeZip(t, filepath.Join(linked, "l.zip"), archiveEntry{"composer.json", `{"name":"acme/linked","version":"5.0.0"}`})
	if err := os.Symlink(linked, filepath.Join(main, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "missing.zip"), filepath.Join(main, "broken.zip")); err != nil {
		t.Fatal(err)
	}
	writeZip(t, filepath.Join(base, "badjson", "x.zip"), archiveEntry{"composer.json", `{"name":}`})
	writeZip(t, filepath.Join(base, "noversion", "x.zip"), archiveEntry{"composer.json", `{"name":"acme/nover"}`})
	writeZip(t, filepath.Join(base, "upper", "X.ZIP"), archiveEntry{"composer.json", packageJSON})
	writeZip(t, filepath.Join(base, "nullfile", "x.zip"), archiveEntry{"composer.json", `null`})
	if err := os.MkdirAll(filepath.Join(base, "empty"), 0o750); err != nil {
		t.Fatal(err)
	}
	urls := []string{main, main + "/", main + "//", base + "/badjson", base + "/noversion", base + "/upper", base + "/nullfile", base + "/empty", base + "/nowhere", base + "/linked/l.zip"}

	for i, url := range urls {
		// Each scan gets its own PHP process: PharData caches archives it failed to open.
		var want localResult
		testphp.Composer(t, artifactScript, map[string]any{"url": url}, &want)
		// PHP 8.6 leaves the folder out of this error, and Pico keeps it, as earlier PHP does.
		want.Error = strings.Replace(want.Error, "RecursiveDirectoryIterator::__construct():", "RecursiveDirectoryIterator::__construct("+url+"):", 1)
		got := localResult{Packages: []string{}}
		repo, err := NewArtifact(mustDecode(t, `{"type":"artifact","url":`+jsonString(url)+`}`), &quietIO{}, os.Environ())
		if err != nil {
			t.Fatal(err)
		}
		pkgs, err := repo.Packages()
		if err != nil {
			got.Error = err.Error()
			if le := (*LoadError)(nil); errors.As(err, &le) {
				got.Previous = le.Err.Error()
			}
		} else {
			got.Packages = dumpAll(pkgs)
			for k, line := range got.Packages {
				got.Packages[k] = strings.TrimRight(line, " ")
			}
			sort.Strings(got.Packages)
			got.Name = repo.Name()
		}
		assertJSON(t, "artifact "+url, i, got, want)
	}
}
