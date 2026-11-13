package install

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/binary"
	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/download"
	"github.com/WendellAdriel/pico/internal/store"
	"github.com/WendellAdriel/pico/internal/testphp"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// zipOf builds an archive with the file modes GitHub zipballs record.
func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, content := range files {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0o644)
		if strings.Contains(name, "/bin/") {
			header.SetMode(0o755)
		}
		f, err := w.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write([]byte(content))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func zipPackage(url, version string) json.RawMessage {
	return json.RawMessage(`{"name": "acme/zipped", "version": "` + version + `", "dist": {"type": "zip", "url": "` + url + `", "reference": "` + version + `"}, "bin": ["bin/run"]}`)
}

// distProject is a project whose composer.json allows the test server's plain HTTP.
func distProject(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "project")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name": "acme/app", "version": "1.0.0", "config": {"secure-http": false}}`
	if err := os.WriteFile(filepath.Join(dir, "composer.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Dist installs come from the store, yet must print and lay out what Composer's archive downloaders do.
func TestDistExecuteMatchesComposer(t *testing.T) {
	archives := map[string][]byte{
		"/v1.zip": zipOf(t, map[string]string{"zipped-1/src/A.php": "<?php // 1\n", "zipped-1/bin/run": "#!/bin/sh\necho 1\n"}),
		"/v2.zip": zipOf(t, map[string]string{"zipped-2/src/A.php": "<?php // 2\n", "zipped-2/src/B.php": "<?php\n", "zipped-2/bin/run": "#!/bin/sh\n"}),
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body, ok := archives[r.URL.Path]; ok {
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	steps := [][]step{
		{{Op: "install", Package: zipPackage(server.URL+"/v1.zip", "1.0.0")}},
		{{Op: "update", Initial: "acme/zipped", Package: zipPackage(server.URL+"/v2.zip", "1.1.0")}},
		{{Op: "uninstall", Initial: "acme/zipped"}},
	}
	composerProject, picoProject := distProject(t), distProject(t)
	var want []stepResult
	testphp.Composer(t, executeScript, map[string]any{"dir": composerProject, "steps": steps}, &want)
	if len(want) != len(steps) {
		t.Fatalf("Composer ran %d steps", len(want))
	}

	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(picoProject)
	for i, stepOps := range steps {
		var errOut bytes.Buffer
		io := &ui.IO{Err: &errOut, Verbosity: ui.Normal}
		config := composerconfig.New(func(string) (string, bool) { return "", false }, false, t.TempDir())
		terminal := transport.TerminalIO{IO: io}
		client, err := transport.New(transport.Settings{MaxJobs: 4}, transport.NewAuth(config, terminal, nil), terminal, transport.NewProxies(func(string) string { return "" }))
		if err != nil {
			t.Fatal(err)
		}
		vendor := filepath.Join(picoProject, "vendor")
		m := &Manager{IO: io, VendorDir: vendor, Cwd: picoProject, Getenv: func(string) (string, bool) { return "", false },
			Binaries: &binary.Installer{IO: io, BinDir: filepath.Join(vendor, "bin"), BinCompat: "auto", VendorDir: vendor},
			Store:    s, Dists: &download.Downloader{HTTP: client, Out: io}, Workers: 2}
		local := localRepository(t, vendor)
		if err := m.Execute(local, operations(t, local, stepOps), true); err != nil {
			t.Fatal(err)
		}
		if got := errOut.String(); got != ui.Format(want[i].Output, false) {
			t.Errorf("step %d output\n got: %q\nwant: %q", i, got, want[i].Output)
		}
		compareTrees(t, "step "+string(rune('0'+i)), withoutInstalledPHP(vendorFiles(t, vendor)), withoutInstalledPHP(want[i].Files))
	}
	if len(want[1].Files) < 5 {
		t.Fatalf("Composer left %v", want[1].Files)
	}
}

// withoutInstalledPHP drops installed.php, whose root entry differs because this project sets config.
func withoutInstalledPHP(files map[string]string) map[string]string {
	delete(files, "composer/installed.php")
	return files
}
