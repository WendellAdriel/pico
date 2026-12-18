package phpinstall

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// The resolution order users rely on: PHP_BINARY, the nearest pico.config.yaml, the nearest
// .php-version, the global choice, then PATH without the shim folder.
func TestResolveOrder(t *testing.T) {
	root := t.TempDir()
	m := &Manager{Dir: filepath.Join(root, "php"), Platform: "linux-x86_64"}
	executable := func(path string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for _, build := range []string{"common/8.4.28", "common/8.3.13", "bulk/8.4.28", "minimal/8.4.28"} {
		executable(filepath.Join(m.Dir, build, "php"))
	}
	build := func(b string) string { return filepath.Join(m.Dir, b, "php") }
	shim, system := filepath.Join(root, "shim"), filepath.Join(root, "usr", "bin")
	executable(filepath.Join(shim, "php"))
	systemPHP := executable(filepath.Join(system, "php"))
	envPHP := executable(filepath.Join(root, "env", "php"))

	write := func(dir, name, content string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name               string
		project, parent    map[string]string
		global             string
		env, chosen        string
		platform           string
		want, source, line string
		missing, intel     bool
	}{
		{name: "PHP_BINARY wins over a pin", env: envPHP, project: map[string]string{"pico.config.yaml": "php: 8.3\n"}, global: "8.4", want: envPHP, source: FromEnv},
		{name: "the PHP_BINARY Pico exported keeps the pin", env: build("common/8.4.28"), chosen: build("common/8.4.28"), project: map[string]string{"pico.config.yaml": "php: 8.3\n"}, want: build("common/8.3.13"), source: FromProject},
		{name: "project php", project: map[string]string{"pico.config.yaml": "php: 8.3\n"}, global: "8.4", want: build("common/8.3.13"), source: FromProject},
		{name: "project php and php-set", project: map[string]string{"pico.config.yaml": "php: 8.4\nphp-set: bulk\n"}, want: build("bulk/8.4.28"), source: FromProject},
		{name: "project php-set alone keeps the global version", project: map[string]string{"pico.config.yaml": "php-set: bulk\n"}, global: "8.4", want: build("bulk/8.4.28"), source: FromGlobal},
		{name: ".php-version major", project: map[string]string{".php-version": "8\n"}, want: build("common/8.4.28"), source: FromFile},
		{name: ".php-version line", project: map[string]string{".php-version": "8.3"}, global: "8.4", want: build("common/8.3.13"), source: FromFile},
		{name: ".php-version patch names its line", project: map[string]string{".php-version": " 8.3.13 \n"}, want: build("common/8.3.13"), source: FromFile},
		{name: "pico.config.yaml beats .php-version in the same folder", project: map[string]string{"pico.config.yaml": "php: 8.4\n", ".php-version": "8.3\n"}, want: build("common/8.4.28"), source: FromProject},
		{name: "a nearer .php-version beats a parent pico.config.yaml", project: map[string]string{".php-version": "8.3\n"}, parent: map[string]string{"pico.config.yaml": "php: 8.4\nphp-set: common\n"}, want: build("common/8.3.13"), source: FromFile},
		{name: "a parent folder's pin", parent: map[string]string{"pico.config.yaml": "php: 8.3\n"}, want: build("common/8.3.13"), source: FromProject},
		{name: "a parent's php-set with a nearer version", project: map[string]string{".php-version": "8.4\n"}, parent: map[string]string{"pico.config.yaml": "php-set: bulk\n"}, want: build("bulk/8.4.28"), source: FromFile},
		{name: "global", global: "8.3", want: build("common/8.3.13"), source: FromGlobal},
		{name: "no choice runs PATH, skipping the shim", want: systemPHP, source: FromPath},
		{name: "a missing build", project: map[string]string{"pico.config.yaml": "php: 8.2\n"}, source: FromProject, missing: true, line: "8.2"},
		{name: "Intel Mac keeps the system PHP without a set", platform: "macos-x86_64", project: map[string]string{"pico.config.yaml": "php: 8.4\n"}, want: systemPHP, source: FromPath, intel: true},
		{name: "Intel Mac runs a chosen minimal build", platform: "macos-x86_64", project: map[string]string{"pico.config.yaml": "php: 8.4\nphp-set: minimal\n"}, want: build("minimal/8.4.28"), source: FromProject},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parent := filepath.Join(root, "work", strconv.Itoa(i))
			dir := filepath.Join(parent, "app")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			for name, content := range tt.project {
				write(dir, name, content)
			}
			for name, content := range tt.parent {
				write(parent, name, content)
			}
			_ = m.ClearGlobal()
			if tt.global != "" {
				if err := m.SetGlobal(Choice{Line: tt.global, Set: "common"}); err != nil {
					t.Fatal(err)
				}
			}
			m.Platform = "linux-x86_64"
			if tt.platform != "" {
				m.Platform = tt.platform
			}
			env := map[string]string{"PATH": shim + string(os.PathListSeparator) + system}
			if tt.env != "" {
				env["PHP_BINARY"], env[ChosenEnv] = tt.env, tt.chosen
			}
			got, err := m.Resolve(dir, shim, func(key string) (string, bool) { v, ok := env[key]; return v, ok })
			if err != nil {
				t.Fatal(err)
			}
			if got.Binary != tt.want || got.Source != tt.source || got.Missing != tt.missing || got.IntelMac != tt.intel {
				t.Errorf("got binary %q from %s (missing %v, intel %v), want %q from %s (missing %v, intel %v)",
					got.Binary, got.Source, got.Missing, got.IntelMac, tt.want, tt.source, tt.missing, tt.intel)
			}
			if tt.line != "" && got.Line() != tt.line {
				t.Errorf("line %q, want %q", got.Line(), tt.line)
			}
		})
	}
}

// Files Pico cannot use choose nothing: a .php-version another manager wrote, such as "system", and a
// broken pico.config.yaml in a parent folder. Links to Pico on PATH or in PHP_BINARY are never the PHP.
func TestResolveSkipsWhatItCannotUse(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "app")
	bin, links := filepath.Join(root, "bin"), filepath.Join(root, "links")
	for _, d := range []string{dir, bin, links} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	php := filepath.Join(bin, "php")
	if err := os.WriteFile(php, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(links, "php")
	if err := os.Symlink(self, link); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{filepath.Join(root, VersionFile): "system\n", filepath.Join(root, "pico.config.yaml"): "php: [\n"} {
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := &Manager{Dir: filepath.Join(root, "php"), Platform: "linux-x86_64"}
	env := map[string]string{"PATH": links + string(os.PathListSeparator) + bin, "PHP_BINARY": link}
	r, err := m.Resolve(dir, "", func(key string) (string, bool) { v, ok := env[key]; return v, ok })
	if err != nil || r.Binary != php || r.Source != FromPath {
		t.Errorf("got %q from %s, %v; want %s from PATH", r.Binary, r.Source, err, php)
	}
}
