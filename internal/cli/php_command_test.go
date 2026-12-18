package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/phpinstall"
	"github.com/WendellAdriel/pico/internal/store"
	"github.com/WendellAdriel/pico/internal/testphp"
)

// phpIndex serves the recorded StaticPHP index from internal/phpinstall/testdata, with each
// linux-x86_64 build replaced by a small archive holding a fake php script.
func phpIndex(t *testing.T) string {
	t.Helper()
	archives := map[string][]byte{}
	// Absolute, since tests may change folder while the server runs.
	recorded, err := filepath.Abs(filepath.Join("..", "phpinstall", "testdata", "index"))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		set, name, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if archive, ok := archives[name]; ok {
			_, _ = w.Write(archive)
			return
		}
		data, err := os.ReadFile(filepath.Join(recorded, set, name)) // #nosec G703 -- the recorded index in testdata.
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(name, "version_") {
			var version map[string]any
			if err := json.Unmarshal(data, &version); err != nil {
				t.Error(err)
			}
			file := "php-" + version["php-version"].(string) + "-cli-linux-x86_64.tar.gz"
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			tw := tar.NewWriter(gz)
			body := "#!/bin/sh\necho fake\n"
			_ = tw.WriteHeader(&tar.Header{Name: "php", Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
			_, _ = tw.Write([]byte(body))
			_ = tw.Close()
			_ = gz.Close()
			archives[file] = buf.Bytes()
			sum := sha256.Sum256(buf.Bytes())
			version["artifacts"].(map[string]any)["linux-x86_64"].(map[string]any)["cli"] = map[string]any{"file": file, "size": buf.Len(), "sha256": hex.EncodeToString(sum[:])}
			data, _ = json.Marshal(version)
		}
		_, _ = w.Write(data) // #nosec G705 -- JSON for the test client.
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// phpEnv points pico php at a fake index and keeps every file under one home.
func phpEnv(index, home string) runOption {
	return func(e *Env, vars map[string]string) {
		vars["COMPOSER_TESTS_ARE_RUNNING"] = "1"
		vars["PICO_PHP_INDEX"] = index
		vars["PICO_PHP_PLATFORM"] = "linux-x86_64"
		vars["HOME"], vars["XDG_DATA_HOME"] = home, filepath.Join(home, "data")
		vars["COMPOSER_HOME"], vars["COMPOSER_CACHE_DIR"] = filepath.Join(home, "composer"), filepath.Join(home, "cache")
		// The fake index is plain http.
		_ = os.MkdirAll(vars["COMPOSER_HOME"], 0o755)
		_ = os.WriteFile(filepath.Join(vars["COMPOSER_HOME"], "config.json"), []byte(`{"config": {"secure-http": false}}`), 0o644)
	}
}

// phpDir is where pico php keeps builds for a phpEnv home: under XDG_DATA_HOME on Linux, and under
// ~/Library/Application Support on macOS.
func phpDir(t *testing.T, home string) string {
	t.Helper()
	data, err := store.DataDir(func(key string) (string, bool) {
		return map[string]string{"HOME": home, "XDG_DATA_HOME": filepath.Join(home, "data")}[key], true
	})
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(data, "pico", "php")
}

// Piped, list prints plain rows; the filters keep installed or not-installed builds; uninstall refuses
// the global PHP and removes nothing.
func TestPHPListFiltersAndUninstallRefusesTheGlobalPHP(t *testing.T) {
	home := t.TempDir()
	env := phpEnv(phpIndex(t), home)
	if r := runApp(t, []string{"php", "install", "8.4"}, env); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	r := runApp(t, []string{"php", "list"}, env)
	if r.code != 0 || !strings.HasPrefix(r.stdout, "version set") || strings.ContainsAny(r.stdout, "╭│") {
		t.Fatalf("list: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	installed := filepath.Join(phpDir(t, home), "common", "8.4.28")
	if !strings.Contains(r.stdout, "8.4     common  8.4.28 installed -       "+installed+"\n") || !strings.Contains(r.stdout, "8.5     bulk    8.5.13 available") {
		t.Errorf("list rows:\n%s", r.stdout)
	}
	if r := runApp(t, []string{"php", "list", "--installed"}, env); strings.Count(r.stdout, "\n") != 2 || strings.Contains(r.stdout, "available") {
		t.Errorf("--installed:\n%s", r.stdout)
	}
	if r := runApp(t, []string{"php", "list", "--uninstalled"}, env); strings.Contains(r.stdout, " installed ") || !strings.Contains(r.stdout, "8.4     bulk") {
		t.Errorf("--uninstalled:\n%s", r.stdout)
	}
	global := filepath.Join(phpDir(t, home), "global.yaml")
	if err := os.WriteFile(global, []byte("version: \"8.4\"\nset: common\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := runApp(t, []string{"php", "uninstall", "8.4"}, env); r.code != 1 || !strings.Contains(r.stderr, "is the global PHP") {
		t.Errorf("uninstall of the global PHP: code %d\n%s", r.code, r.stderr)
	}
	if _, err := os.Stat(filepath.Join(installed, "php")); err != nil {
		t.Errorf("the refused uninstall removed the build: %v", err)
	}
}

// An unknown key and a value PHP rejects at startup leave php.ini byte for byte as it was.
func TestPHPIniRejectsUnknownKeysAndBadValues(t *testing.T) {
	host, err := exec.LookPath("php")
	if err != nil {
		t.Skip("needs php on PATH to stand in for an installed build")
	}
	home := t.TempDir()
	env := phpEnv(phpIndex(t), home)
	build := filepath.Join(phpDir(t, home), "common", "8.4.28")
	if err := os.MkdirAll(build, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(build, "php"), []byte("#!/bin/sh\nexec "+host+" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if r := runApp(t, []string{"php", "ini", "memory_limit", "512M"}, env); r.code != 0 {
		t.Fatalf("set: code %d\n%s", r.code, r.stderr)
	}
	ini := filepath.Join(phpDir(t, home), "php.ini")
	before, err := os.ReadFile(ini)
	if err != nil || !strings.HasSuffix(string(before), "memory_limit = 512M\n") {
		t.Fatalf("php.ini: %q %v", before, err)
	}
	// A conf.d file that sets the key would hide a bad value from PHP's startup check.
	confd := filepath.Join(phpDir(t, home), "conf.d")
	if err := os.WriteFile(filepath.Join(confd, "memory.ini"), []byte("memory_limit = 256M\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"memroy_limit", "1G"}, `Did you mean "memory_limit"?`},
		{[]string{"memory_limit", "1X"}, "PHP rejected memory_limit = 1X: Invalid quantity"},
	} {
		r := runApp(t, append([]string{"php", "ini"}, test.args...), env)
		if after, _ := os.ReadFile(ini); r.code != 1 || !strings.Contains(r.stderr, test.want) || !bytes.Equal(after, before) {
			t.Errorf("%v: code %d, php.ini changed %v\n%s", test.args, r.code, !bytes.Equal(after, before), r.stderr)
		}
	}
	// A good value replaces a bad one that is already in php.ini.
	if err := os.WriteFile(ini, []byte("memory_limit = 1X\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := runApp(t, []string{"php", "ini", "memory_limit", "512M"}, env); r.code != 0 || !strings.Contains(r.stderr, "conf.d/memory.ini also sets memory_limit") {
		t.Errorf("good value over a bad one: code %d\n%s", r.code, r.stderr)
	}
}

// An install that fails before its download starts exits instead of waiting for a progress bar.
func TestPHPInstallFailsWhenTheCacheCannotBeWritten(t *testing.T) {
	home := t.TempDir()
	blocker := filepath.Join(home, "file")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	r := runAppContext(t, ctx, []string{"php", "install", "8.4"}, phpEnv(phpIndex(t), home), withEnv("COMPOSER_CACHE_DIR", filepath.Join(blocker, "cache")),
		withTerminals(), withEnv("TERM", "xterm-256color"))
	if r.code != 1 || ctx.Err() != nil {
		t.Errorf("code %d, context %v\n%s%s", r.code, ctx.Err(), r.stdout, r.stderr)
	}
}

// On a color terminal, install and list draw Pico's design: the header, the steps and framed panels.
func TestPHPDrawsOnAColorTerminal(t *testing.T) {
	env := phpEnv(phpIndex(t), t.TempDir())
	terminal := []runOption{withTerminals(), withEnv("TERM", "xterm-256color"), withOneStream(), withEnv("COLUMNS", "60")}
	r := runApp(t, []string{"php", "install", "8.4", "--no-progress"}, append(terminal, env)...)
	plain := ansi.Strip(r.stdout)
	if r.code != 0 || !strings.Contains(plain, "pico  php  install  8.4 common") || !strings.Contains(plain, "✓ Checksum matches the StaticPHP index") ||
		!strings.Contains(plain, "› pico php use 8.4") {
		t.Fatalf("install: code %d\n%s", r.code, plain)
	}
	r = runApp(t, []string{"php", "list"}, append(terminal, env)...)
	plain = ansi.Strip(r.stdout)
	if r.code != 0 || !strings.Contains(plain, "╭─ Installed") || !strings.Contains(plain, "╭─ Available") || !strings.Contains(plain, "1 installed") {
		t.Fatalf("list: code %d\n%s", r.code, plain)
	}
	for line := range strings.Lines(plain) {
		if ansi.StringWidth(strings.TrimRight(line, "\n")) > 60 {
			t.Errorf("line wider than 60 columns: %q", line)
		}
	}
}

// A pinned build runs every way a script can start PHP: @php, $PHP_BINARY and a bare php line, and
// each gets the shared php.ini. The php on PATH never runs.
func TestScriptsRunThePinnedPHP(t *testing.T) {
	real, err := exec.LookPath(testphp.Binary())
	if err != nil {
		t.Skip("no PHP to run")
	}
	home, dir, bin := t.TempDir(), t.TempDir(), t.TempDir()
	log := filepath.Join(t.TempDir(), "runs")
	m, err := phpinstall.Local(func(key string) (string, bool) {
		if key == "HOME" {
			return home, true
		}
		return "", false
	})
	if err != nil {
		t.Fatal(err)
	}
	fake := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\necho \"$0 $PHPRC\" >> " + log + "\nexec " + real + " \"$@\"\n"
		if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	pinned := filepath.Join(m.Dir, "common", "8.3.13", "php")
	fake(pinned)
	fake(filepath.Join(m.Dir, "common", "8.4.28", "php"))
	fake(filepath.Join(bin, "php"))
	files := map[string]string{
		"composer.json":    `{"name": "acme/app", "scripts": {"bare": "php -r ''", "at": "@php -r ''", "env": "\"$PHP_BINARY\" -r ''"}}`,
		"pico.config.yaml": "php: \"8.3\"\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.SetGlobal(phpinstall.Choice{Line: "8.4", Set: "common"}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	for _, script := range []string{"bare", "at", "env"} {
		_ = os.Remove(log)
		r := runApp(t, []string{"run-script", script}, inDir(dir), withEnv("HOME", home), withEnv("PATH", bin+":/usr/bin:/bin"))
		if r.code != 0 {
			t.Fatalf("%s exited %d:\n%s", script, r.code, r.stderr)
		}
		runs, _ := os.ReadFile(log)
		want := pinned + " " + m.IniFile() + "\n"
		if len(runs) == 0 || strings.ReplaceAll(string(runs), want, "") != "" {
			t.Errorf("%s ran:\n%swant only %s", script, runs, want)
		}
	}
}

// A pin outside require.php stops the command before it resolves; a config.platform.php on another
// line only warns.
func TestPinnedPHPMustFitRequirePHP(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	m, err := phpinstall.Local(func(key string) (string, bool) { return home, key == "HOME" })
	if err != nil {
		t.Fatal(err)
	}
	build := filepath.Join(m.Dir, "common", "8.3.13", "php")
	if err := os.MkdirAll(filepath.Dir(build), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(build, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pico.config.yaml"), []byte("php: \"8.3\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	for manifest, want := range map[string]string{
		`{"require": {"php": "^8.4"}}`:                                           "PHP 8.3.13 does not fit require.php ^8.4",
		`{"require": {"php": "^8.2"}, "config": {"platform": {"php": "8.2.0"}}}`: "config.platform.php is 8.2.0, but Pico runs PHP 8.3.13",
	} {
		if err := os.WriteFile(filepath.Join(dir, "composer.json"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
		r := runApp(t, []string{"validate", "--no-check-publish"}, inDir(dir), withEnv("HOME", home))
		if !strings.Contains(strings.Join(strings.Fields(r.stderr+r.stdout), " "), want) {
			t.Errorf("%s: output lacks %q:\n%s%s", manifest, want, r.stdout, r.stderr)
		}
	}
	// --ignore-platform-reqs skips the php requirement, as it does for the resolver.
	r := runApp(t, []string{"install", "--ignore-platform-reqs", "--dry-run"}, inDir(dir), withEnv("HOME", home))
	if strings.Contains(r.stderr, "does not fit require.php") {
		t.Errorf("--ignore-platform-reqs still stopped on require.php:\n%s", r.stderr)
	}
}

// Commands that run no PHP ignore a pinned build that is not installed, so --version and config work.
func TestCommandsWithoutPHPIgnoreAMissingPin(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	for name, content := range map[string]string{"pico.config.yaml": "php: \"8.2\"\n", "composer.json": `{"name": "acme/app"}`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	for _, args := range [][]string{{"--version"}, {}, {"config", "--list"}, {"validate", "--help"}} {
		if r := runApp(t, args, inDir(dir), withEnv("HOME", home)); r.code != 0 || strings.Contains(r.stderr, "not installed") {
			t.Errorf("%v: exit %d\n%s", args, r.code, r.stderr)
		}
	}
	if r := runApp(t, []string{"validate"}, inDir(dir), withEnv("HOME", home)); !strings.Contains(r.stderr, "PHP 8.2 (common) is not installed") {
		t.Errorf("validate ran without the pinned PHP:\n%s", r.stderr)
	}
}

// A missing extension keeps Composer's text when piped; the card names the set that has it.
func TestMissingExtensionNamesASet(t *testing.T) {
	dir := t.TempDir()
	manifest := `{"name": "acme/app", "require": {"ext-swoole": "*"}, "repositories": [{"packagist.org": false}]}`
	if err := os.WriteFile(filepath.Join(dir, "composer.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	env := phpEnv(phpIndex(t), t.TempDir())
	t.Chdir(dir)
	piped := runApp(t, []string{"update"}, env, inDir(dir))
	if piped.code == 0 || !strings.Contains(piped.stderr, "requires PHP extension ext-swoole") || strings.Contains(piped.stderr, "pico php") {
		t.Fatalf("piped: code %d\n%s", piped.code, piped.stderr)
	}
	// Verbose output logs every request, so the hint must make none there.
	verbose := runApp(t, []string{"update", "-vvv"}, env, inDir(dir))
	if strings.Contains(verbose.stderr, "versions.json") || strings.Contains(verbose.stderr, "pico php") {
		t.Errorf("-vvv asked the PHP index:\n%s", verbose.stderr)
	}
	r := runApp(t, []string{"update"}, env, inDir(dir), withTerminals(), withEnv("TERM", "xterm-256color"), withOneStream(), withEnv("COLUMNS", "100"))
	if plain := ansi.Strip(r.stdout); !strings.Contains(plain, "› pico php pin 8.5 --set bulk for a PHP with swoole") {
		t.Errorf("card lacks the set:\n%s", plain)
	}
}

// list and info name the build the current folder pins as the project's.
func TestPHPListShowsTheProjectBuild(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	env := phpEnv(phpIndex(t), home)
	if r := runApp(t, []string{"php", "install", "8.3", "--no-progress"}, env); r.code != 0 {
		t.Fatalf("install: %d\n%s", r.code, r.stderr)
	}
	if err := os.WriteFile(filepath.Join(dir, "pico.config.yaml"), []byte("php: \"8.3\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := runApp(t, []string{"php", "list", "--installed"}, env, inDir(dir))
	if row := strings.Fields(strings.Split(r.stdout, "\n")[1]); r.code != 0 || len(row) < 5 || row[0] != "8.3" || row[4] != "project" {
		t.Errorf("list: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	r = runApp(t, []string{"php", "info"}, env, inDir(dir))
	if !strings.Contains(r.stdout, "chosen by: project") {
		t.Errorf("info:\n%s%s", r.stdout, r.stderr)
	}
}
