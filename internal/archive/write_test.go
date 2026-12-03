package archive

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Each format reads back with the files, their executable bit and the empty directories that were kept.
func TestWriteRoundTripsEveryFormat(t *testing.T) {
	src := t.TempDir()
	for name, content := range map[string]string{"composer.json": "{}", "src/Lib.php": "<?php\n", "bin/tool": "#!/bin/sh\n"} {
		path := filepath.Join(src, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(src, "bin/tool"), 0o755); err != nil { // #nosec G302 -- a test binary.
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(src, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	kept := []string{"bin/tool", "composer.json", "empty", "src/Lib.php"}
	for _, format := range Formats {
		t.Run(format, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "out."+format)
			files, err := Write(target, format, src, kept)
			if err != nil || files != 3 {
				t.Fatalf("files %d, err %v", files, err)
			}
			kind := "tar"
			if format == "zip" {
				kind = "zip"
			}
			out := t.TempDir()
			if err := Extract(context.Background(), Request{Package: "acme/app", Type: kind, File: target, Dir: out, Limits: DefaultLimits}); err != nil {
				t.Fatal(err)
			}
			if got, _ := os.ReadFile(filepath.Join(out, "src/Lib.php")); string(got) != "<?php\n" {
				t.Errorf("src/Lib.php = %q", got)
			}
			if info, err := os.Stat(filepath.Join(out, "empty")); err != nil || !info.IsDir() {
				t.Errorf("empty directory missing: %v", err)
			}
			if info, err := os.Stat(filepath.Join(out, "bin/tool")); runtime.GOOS != "windows" && (err != nil || info.Mode()&0o100 == 0) {
				t.Errorf("bin/tool lost its executable bit: %v %v", info, err)
			}
		})
	}
}
