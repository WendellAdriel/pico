package parity

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestPrivateRepositoryMatchesComposer installs from a Composer repository that answers only with HTTP basic
// credentials from the project's auth.json: the metadata and the dist both need them. Without credentials
// and without a terminal, both tools fail.
func TestPrivateRepositoryMatchesComposer(t *testing.T) {
	oracle := pinnedOracle(t)
	// The repository is a local server, which COMPOSER_DISABLE_NETWORK would refuse.
	oracle.Env = slices.DeleteFunc(slices.Clone(oracle.Env), func(v string) bool { return strings.HasPrefix(v, "COMPOSER_DISABLE_NETWORK=") })
	pico := buildPico(t)
	withUmask022(t)

	var dist bytes.Buffer
	archive := zip.NewWriter(&dist)
	for name, content := range map[string]string{
		"composer.json":  `{"name": "acme/private", "autoload": {"psr-4": {"Acme\\Private\\": "src/"}}}`,
		"src/Widget.php": "<?php\n\nnamespace Acme\\Private;\n\nclass Widget {}\n",
	} {
		w, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, pass, ok := r.BasicAuth(); !ok || user != "reader" || pass != "s3cret" {
			w.Header().Set("WWW-Authenticate", `Basic realm="private"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/packages.json":
			_, _ = w.Write([]byte(`{"packages": {"acme/private": {"1.2.0": {"name": "acme/private", "version": "1.2.0",
				"autoload": {"psr-4": {"Acme\\Private\\": "src/"}},
				"dist": {"type": "zip", "url": "` + server.URL + `/dist/acme-private-1.2.0.zip", "reference": "abc123"}}}}}`))
		case "/dist/acme-private-1.2.0.zip":
			_, _ = w.Write(dist.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	manifest := `{"name": "acme/app", "repositories": [{"type": "composer", "url": "` + server.URL + `"}, {"packagist.org": false}],
		"config": {"secure-http": false}}`
	auth := `{"http-basic": {"` + strings.TrimPrefix(server.URL, "http://") + `": {"username": "reader", "password": "s3cret"}}}`

	for _, withAuth := range []bool{true, false} {
		name := "with credentials"
		if !withAuth {
			name = "without credentials"
		}
		t.Run(name, func(t *testing.T) {
			composerProject, picoProject := t.TempDir(), t.TempDir()
			for _, project := range []string{composerProject, picoProject} {
				writeTestFile(t, filepath.Join(project, "composer.json"), manifest)
				if withAuth {
					writeTestFile(t, filepath.Join(project, "auth.json"), auth)
				}
			}
			// Pico writes composer.lock too, so the trees compare.
			writeTestFile(t, filepath.Join(picoProject, "pico.config.yaml"), "composer-lock: true\n")
			composerOracle := oracle
			composerOracle.Home = t.TempDir()
			picoOracle := Oracle{PHP: pico, Home: t.TempDir(), Env: oracle.Env}
			picoOracle.Env = append(picoOracle.Env, "PICO_STORE_DIR="+filepath.Join(picoOracle.Home, "store"))

			steps := [][]string{{"require", "acme/private:^1.2", "-n"}}
			if withAuth {
				// A fresh install from the lock fetches the dist again, with the credentials.
				steps = append(steps, []string{"install", "-n"})
			}
			for i, args := range steps {
				if i > 0 {
					for _, project := range []string{composerProject, picoProject} {
						if err := os.RemoveAll(filepath.Join(project, "vendor")); err != nil {
							t.Fatal(err)
						}
					}
				}
				want := mustRun(t, composerOracle, composerProject, args)
				got, err := picoOracle.runBinary(context.Background(), picoProject, args...)
				if err != nil {
					t.Fatal(err)
				}
				label := strings.Join(args, " ")
				if got.ExitCode != want.ExitCode {
					t.Fatalf("%s: exit code %d, Composer %d\n pico:\n%s\n composer:\n%s", label, got.ExitCode, want.ExitCode, got.Stderr, want.Stderr)
				}
				if withAuth && got.ExitCode != 0 {
					t.Fatalf("%s failed:\n%s", label, got.Stderr)
				}
				if !withAuth {
					// Neither tool may print the password it never had, and both name the 401.
					for _, out := range []string{got.Stderr, want.Stderr} {
						if !strings.Contains(out, "401") {
							t.Errorf("%s: stderr lacks the 401:\n%s", label, out)
						}
					}
				}
				compareTrees(t, snapshotTree(t, picoProject), snapshotTree(t, composerProject))
				if t.Failed() {
					t.Fatalf("after %s\n pico:\n%s%s\n composer:\n%s%s", label, got.Stdout, got.Stderr, want.Stdout, want.Stderr)
				}
			}
			if withAuth {
				if _, err := os.Stat(filepath.Join(picoProject, "vendor", "acme", "private", "src", "Widget.php")); err != nil {
					t.Errorf("the private package is not installed: %v", err)
				}
				// The store keeps no credentials.
				if found := grepTree(t, filepath.Join(picoOracle.Home, "store"), "s3cret"); found != "" {
					t.Errorf("the store holds the password in %s", found)
				}
			}
		})
	}
}

// grepTree returns the first file under root that contains text, or "".
func grepTree(t *testing.T, root, text string) string {
	t.Helper()
	found := ""
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || found != "" {
			return nil //nolint:nilerr // A missing or unreadable store holds no password.
		}
		if data, err := os.ReadFile(path); err == nil && bytes.Contains(data, []byte(text)) { // #nosec G304 G122 -- the test's own store.
			found = path
		}
		return nil
	})
	return found
}
