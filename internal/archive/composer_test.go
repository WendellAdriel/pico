package archive

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

// php runs a script with phar writes allowed, which only the command line can turn on.
func php(t *testing.T, script string, input, out any) {
	t.Helper()
	encoded, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), testphp.Binary(), "-d", "phar.readonly=0", "-d", "display_errors=stderr", "-r", // #nosec G204 -- PHP comes from the test environment.
		`$input = json_decode(stream_get_contents(STDIN), true);`+script)
	cmd.Stdin = bytes.NewReader(encoded)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("php: %v\n%s\n%s", err, output, stderr.Bytes())
	}
	if err := json.Unmarshal(output, out); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
}

// oldPhar reports whether PHP is older than 8.5, the PHP whose Phar behavior Pico follows. PHP 8.1 also
// writes empty directories from a phar and skips any tar entry whose name starts with ".phar".
func oldPhar(t *testing.T) bool {
	t.Helper()
	var id int
	php(t, `echo PHP_VERSION_ID;`, nil, &id)
	return id < 80500
}

// TestPharMatchesPHP builds phars with PHP, extracts them with Phar::extractTo as PharDownloader does,
// and compares the files and errors with Pico's reader.
func TestPharMatchesPHP(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the comparison checks executable bits")
	}
	dir := t.TempDir()
	type pharCase struct {
		Name      string `json:"name"`
		Signature int    `json:"signature"`
		Compress  int    `json:"compress"`
		Corrupt   bool   `json:"corrupt"`
	}
	cases := []pharCase{
		{Name: "sha256", Signature: 3},
		{Name: "sha1", Signature: 2},
		{Name: "md5", Signature: 1},
		{Name: "sha512", Signature: 4},
		{Name: "gzip", Signature: 3, Compress: 4096},
		{Name: "corrupt", Signature: 3, Corrupt: true},
	}
	old := oldPhar(t)
	var created bool
	php(t, `
		foreach ($input['cases'] as $case) {
			$phar = new Phar($input['dir'].'/'.$case['name'].'.phar');
			$phar->addFromString('src/a.php', '<?php echo 1;');
			$phar->addFromString('bin/tool', str_repeat('#!/usr/bin/env php', 20));
			$phar->addFromString('empty', '');
			$phar->addEmptyDir('unused');
			$phar['bin/tool']->chmod(0755);
			$phar->setSignatureAlgorithm($case['signature']);
			if ($case['compress']) { $phar->compressFiles($case['compress']); }
		}
		echo 'true';
	`, map[string]any{"dir": dir, "cases": cases}, &created)
	for _, c := range cases {
		if !c.Corrupt {
			continue
		}
		// A new PHP process has to read the corrupted file: phar caches every archive it has opened.
		file := filepath.Join(dir, c.Name+".phar")
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, bytes.Replace(data, []byte("<?php echo 1;"), []byte("X?php echo 1;"), 1), 0o644); err != nil { // #nosec G703 -- a test fixture.
			t.Fatal(err)
		}
	}
	var results map[string]*string
	php(t, `
		$results = [];
		foreach ($input['cases'] as $case) {
			try {
				(new Phar($input['dir'].'/'.$case['name'].'.phar'))->extractTo($input['dir'].'/php-'.$case['name'], null, true);
				$results[$case['name']] = null;
			} catch (\Throwable $e) {
				$results[$case['name']] = $e->getMessage();
			}
		}
		echo json_encode($results);
	`, map[string]any{"dir": dir, "cases": cases}, &results)

	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			out := filepath.Join(dir, "pico-"+c.Name)
			if err := os.Mkdir(out, 0o755); err != nil {
				t.Fatal(err)
			}
			err := Extract(context.Background(), Request{Package: "acme/pkg", Type: "phar", File: filepath.Join(dir, c.Name+".phar"), Dir: out, Limits: DefaultLimits})
			if want := results[c.Name]; want != nil {
				if err == nil || err.Error() != *want {
					t.Fatalf("err = %v, want %q", err, *want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := readTree(t, filepath.Join(dir, "php-"+c.Name))
			if old {
				delete(want, "unused")
			}
			assertTree(t, out, want)
		})
	}
}

// TestTarMatchesPharData extracts the same tars with PharData, as TarDownloader does, and with Pico.
func TestTarMatchesPharData(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the comparison checks executable bits")
	}
	dir := t.TempDir()
	tars := map[string][]entry{
		"links": {
			{name: "pkg/", dir: true},
			{name: "pkg/a.txt", body: "hi", mode: 0o600},
			{name: "pkg/bin/run", body: "x", mode: 0o750},
			{name: "pkg/d/link", link: "../a.txt"},
			{name: "pkg/esc", link: "../../../etc/passwd"},
			{name: "pkg/hard", hard: "pkg/a.txt"},
		},
		"phar metadata": {
			{name: ".phar/notes", body: "notes"},
			{name: ".pharx", body: "kept"},
			{name: "a", body: "a"},
		},
	}
	files := map[string]string{}
	for name, entries := range tars {
		files[name] = filepath.Join(dir, name+".tar")
		if err := os.WriteFile(files[name], tarBytes(t, entries), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var results map[string]*string
	php(t, `
		$results = [];
		foreach ($input as $name => $file) {
			try {
				(new PharData($file))->extractTo($file.'-php', null, true);
				$results[$name] = null;
			} catch (\Throwable $e) {
				$results[$name] = $e->getMessage();
			}
		}
		echo json_encode($results);
	`, files, &results)
	old := oldPhar(t)
	for name, file := range files {
		t.Run(name, func(t *testing.T) {
			if old && name == "phar metadata" {
				t.Skip("PHP before 8.5 also skips .pharx")
			}
			if results[name] != nil {
				t.Fatalf("PharData failed: %s", *results[name])
			}
			out := file + "-pico"
			if err := os.Mkdir(out, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := Extract(context.Background(), Request{Package: "acme/pkg", Type: "tar", File: file, Dir: out, Limits: DefaultLimits}); err != nil {
				t.Fatal(err)
			}
			assertTree(t, out, readTree(t, file+"-php"))
		})
	}
}
