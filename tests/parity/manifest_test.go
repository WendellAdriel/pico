package parity

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/lock"
)

// pico init -n writes pico.yaml and a composer.json with the data and content hash Composer's init -n
// writes for the same options.
func TestInitStartsANewProjectLikeComposer(t *testing.T) {
	oracle := pinnedOracle(t)
	pico := Oracle{PHP: buildPico(t), Home: t.TempDir(), Env: oracle.Env}
	defaults := []string{"COMPOSER_DEFAULT_VENDOR=acme", "COMPOSER_DEFAULT_AUTHOR=Jane Doe", "COMPOSER_DEFAULT_EMAIL=jane@example.com", "COMPOSER_DEFAULT_LICENSE=MIT"}
	cases := []struct {
		options, env []string
	}{
		{options: []string{"--name", "acme/app", "--author", "Jane Doe <jane@example.com>", "--require", "acme/lib:^1.0"}},
		{options: []string{"--name", "acme/app", "--author", "Jane Doe", "--description", "An app", "--type", "project", "--homepage", "https://x.test",
			"--require-dev", "acme/t:^2", "--stability", "dev", "--license", "MIT", "--repository", "https://repo.test", "--autoload", "src/"}},
		{options: []string{"--name", "acme/my_cool-app", "--author", "Jane Doe <jane@example.com>", "--autoload", "lib/", "--repository", `{"type":"vcs","url":"https://g.test/x"}`}},
		{options: []string{"--name", "Bad/Name"}},
		{options: []string{"--name", "acme/app", "--require", "acme/lib"}},
		// The COMPOSER_DEFAULT_* variables fill the name's vendor, the author and the license.
		{env: defaults},
	}
	for _, test := range cases {
		options := test.options
		args := append([]string{"init", "-n"}, options...)
		// Both projects sit in a folder named app, since init -n names the package after its folder.
		composerDir, picoDir := filepath.Join(t.TempDir(), "app"), filepath.Join(t.TempDir(), "app")
		for _, dir := range []string{composerDir, picoDir} {
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		composer, picoRun := oracle, pico
		composer.Home = t.TempDir()
		composer.Env = append(slices.Clone(oracle.Env), test.env...)
		picoRun.Env = append(slices.Clone(pico.Env), test.env...)
		want := mustRun(t, composer, composerDir, args)
		got, err := picoRun.runBinary(context.Background(), picoDir, args...)
		if err != nil {
			t.Fatal(err)
		}
		if got.ExitCode != want.ExitCode {
			t.Errorf("%v: exit %d, Composer %d\n%s", options, got.ExitCode, want.ExitCode, got.Stderr)
			continue
		}
		if want.ExitCode != 0 {
			continue
		}
		wantJSON, gotJSON := readFile(t, composerDir, "composer.json"), readFile(t, picoDir, "composer.json")
		var a, b any
		_ = json.Unmarshal(wantJSON, &a)
		_ = json.Unmarshal(gotJSON, &b)
		if !reflect.DeepEqual(a, b) {
			t.Errorf("%v:\n got %s\nwant %s", options, gotJSON, wantJSON)
		}
		hashA, _ := lock.ContentHash(wantJSON)
		hashB, _ := lock.ContentHash(gotJSON)
		if hashA != hashB {
			t.Errorf("%v: content hash %s, Composer %s", options, hashB, hashA)
		}
		if _, err := os.Stat(filepath.Join(picoDir, "pico.yaml")); err != nil {
			t.Errorf("%v: no pico.yaml", options)
		}
	}
}

// After pico init, Composer reads the generated composer.json as it read the original: validate passes,
// and the lock it resolves has the same content hash.
func TestComposerReadsTheGeneratedManifest(t *testing.T) {
	oracle := pinnedOracle(t)
	pico := Oracle{PHP: buildPico(t), Home: t.TempDir(), Env: oracle.Env}
	withUmask022(t)
	hashes := map[bool]string{}
	for _, converted := range []bool{false, true} {
		project := t.TempDir()
		if err := (Case{Dir: filepath.Join("testdata", "fixtures", "app")}).Prepare(project); err != nil {
			t.Fatal(err)
		}
		if converted {
			if result, err := pico.runBinary(context.Background(), project, "init"); err != nil || result.ExitCode != 0 {
				t.Fatalf("pico init exited %d (%v):\n%s", result.ExitCode, err, result.Stderr)
			}
			if !strings.Contains(string(readFile(t, project, "pico.yaml")), "dependencies:") {
				t.Fatalf("pico.yaml:\n%s", readFile(t, project, "pico.yaml"))
			}
		}
		composer := oracle
		composer.Home = t.TempDir()
		if result := mustRun(t, composer, project, []string{"validate", "--no-check-publish", "--no-check-lock"}); result.ExitCode != 0 {
			t.Errorf("composer validate (converted %t) exited %d:\n%s", converted, result.ExitCode, result.Stderr)
		}
		if result := mustRun(t, composer, project, []string{"update", "--no-install"}); result.ExitCode != 0 {
			t.Fatalf("composer update (converted %t) exited %d:\n%s", converted, result.ExitCode, result.Stderr)
		}
		var locked struct {
			ContentHash string `json:"content-hash"`
		}
		_ = json.Unmarshal(readFile(t, project, "composer.lock"), &locked)
		hashes[converted] = locked.ContentHash
		if converted {
			goBackToComposer(t, pico, composer, project)
		}
	}
	if hashes[false] == "" || hashes[false] != hashes[true] {
		t.Errorf("content hashes: original %q, generated %q", hashes[false], hashes[true])
	}
}

// goBackToComposer follows "Going back to Composer" in migrating.md: auth-export writes auth.json, Pico's
// files go, and Composer installs the project with the credentials it now reads.
func goBackToComposer(t *testing.T, pico, composer Oracle, project string) {
	t.Helper()
	writeTestFile(t, filepath.Join(project, "pico.auth.yaml"), "repo.example.org:\n  username: reader\n  password: s3cret\n")
	if result, err := pico.runBinary(context.Background(), project, "auth-export"); err != nil || result.ExitCode != 0 {
		t.Fatalf("pico auth-export exited %d (%v):\n%s", result.ExitCode, err, result.Stderr)
	}
	for _, name := range []string{"pico.yaml", "pico.lock", "pico.config.yaml", "pico.auth.yaml"} {
		if err := os.Remove(filepath.Join(project, name)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if result := mustRun(t, composer, project, []string{"install"}); result.ExitCode != 0 {
		t.Fatalf("composer install after leaving Pico exited %d:\n%s", result.ExitCode, result.Stderr)
	}
	if _, err := os.Stat(filepath.Join(project, "vendor", "acme", "lib")); err != nil {
		t.Errorf("composer install left out acme/lib: %v", err)
	}
	result := mustRun(t, composer, project, []string{"config", "--auth", "http-basic.repo.example.org"})
	if result.ExitCode != 0 || !strings.Contains(result.Stdout, `"username":"reader"`) || !strings.Contains(result.Stdout, `"password":"s3cret"`) {
		t.Errorf("composer reads http-basic.repo.example.org as %q (exit %d):\n%s", result.Stdout, result.ExitCode, result.Stderr)
	}
}

// Interactive pico init asks Composer's questions in Composer's words when piped, and writes the same
// composer.json, .gitignore and .gitattributes.
func TestInitAsksLikeComposer(t *testing.T) {
	oracle := pinnedOracle(t)
	pico := Oracle{PHP: buildPico(t), Env: oracle.Env}
	repo := `{"type":"package","package":[{"name":"acme/lib","version":"1.0.0","description":"A library"},{"name":"acme/lib","version":"1.2.1","description":"A library"},` +
		`{"name":"acme/log","version":"2.0.7","description":"Logs","abandoned":"acme/newlog"},{"name":"acme/tool","version":"0.5.0"}]}`
	repos := []string{"--repository", `{"packagist.org":false}`, "--repository", repo}
	tests := []struct {
		name, stdin string
		args        []string
		// failure is the message of the exception the run ends with.
		failure string
		git     bool
		files   []string
		env     []string
	}{
		// A search with a listed number, a typed name with its constraint, strict yes/no answers.
		{"dependencies", "Bad/Name\nacme/app\nAn app\nn\nbeta\nproject\nMIT\nyes\nacme\n0\n\n\nmaybe\nyes\nacme/tool\n^0.5\n\n\nyes\nn\n", repos, "", false, nil, nil},
		{"declined", "acme/app\n\nJane Doe <jane@example.com>\n\n\n\nn\nn\nn\nno\n", repos, "", false, nil, nil},
		{"bad-license", "acme/app\n\nn\n\n\nNOT-A-LICENSE\n", repos, "Invalid license provided: NOT-A-LICENSE.", false, nil, nil},
		{"git-files", "acme/app\n\nn\nnope\n\n\n\nn\nn\nlib\nn\n\nyes\nyes\n", repos, "", true, []string{".gitignore", ".gitattributes"}, nil},
		{"dump-autoload", "\n\nn\n\nlibrary\n\nn\nn\n\n\n", []string{"--name", "acme/app"}, "", false, []string{"vendor/autoload.php"}, nil},
		// Every default answer: the COMPOSER_DEFAULT_* variables fill the vendor, the author and the license.
		{"default-env", "\n\n\n\n\n\nn\nn\n\n\n", nil, "", false, nil,
			[]string{"COMPOSER_DEFAULT_VENDOR=acme", "COMPOSER_DEFAULT_AUTHOR=Jane Doe", "COMPOSER_DEFAULT_EMAIL=jane@example.com", "COMPOSER_DEFAULT_LICENSE=MIT"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// The same folder name for both, as the default package name comes from it.
			composerDir, picoDir := filepath.Join(t.TempDir(), "proj"), filepath.Join(t.TempDir(), "proj")
			for _, dir := range []string{composerDir, picoDir} {
				if err := os.MkdirAll(filepath.Join(dir, map[bool]string{true: ".git", false: "."}[test.git]), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			composer, picoRun := oracle, pico
			composer.Home, picoRun.Home = t.TempDir(), t.TempDir()
			composer.Env = append(slices.Clone(oracle.Env), append([]string{"COMPOSER_TESTS_ARE_RUNNING=1"}, test.env...)...)
			picoRun.Env = append(slices.Clone(pico.Env), append([]string{"COMPOSER_TESTS_ARE_RUNNING=1", "PICO_STORE_DIR=" + filepath.Join(picoRun.Home, "store")}, test.env...)...)
			composer.Stdin, picoRun.Stdin = test.stdin, test.stdin
			args := append([]string{"init"}, test.args...)
			want := mustRun(t, composer, composerDir, args)
			got, err := picoRun.runBinary(context.Background(), picoDir, args...)
			if err != nil {
				t.Fatal(err)
			}
			if got.ExitCode != want.ExitCode {
				t.Errorf("exit %d, Composer %d", got.ExitCode, want.ExitCode)
			}
			compareOutput(t, "stdout", got.Stdout, picoDir, want.Stdout, composerDir)
			// An exception draws as Pico's error box, so only its message is compared.
			if test.failure != "" {
				if !strings.Contains(strings.Join(strings.Fields(got.Stderr), " "), test.failure) {
					t.Errorf("stderr has no %q:\n%s", test.failure, got.Stderr)
				}
			} else {
				compareOutput(t, "stderr", got.Stderr, picoDir, want.Stderr, composerDir)
			}
			for _, name := range append([]string{"composer.json"}, test.files...) {
				wantData, wantErr := os.ReadFile(filepath.Join(composerDir, name)) // #nosec G304 -- the test's own directory.
				gotData, gotErr := os.ReadFile(filepath.Join(picoDir, name))       // #nosec G304 -- the test's own directory.
				if (wantErr == nil) != (gotErr == nil) {
					t.Errorf("%s: Pico %v, Composer %v", name, gotErr, wantErr)
					continue
				}
				if name == "composer.json" && wantErr == nil {
					hashA, _ := lock.ContentHash(wantData)
					hashB, _ := lock.ContentHash(gotData)
					if hashA != hashB {
						t.Errorf("content hash %s, Composer %s\n got %s\nwant %s", hashB, hashA, gotData, wantData)
					}
				} else if name != "vendor/autoload.php" && string(gotData) != string(wantData) {
					t.Errorf("%s:\n got %q\nwant %q", name, gotData, wantData)
				}
			}
		})
	}
}

func readFile(t *testing.T, dir, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name)) // #nosec G304 -- the test's own directory.
	if err != nil {
		t.Fatal(err)
	}
	return data
}
