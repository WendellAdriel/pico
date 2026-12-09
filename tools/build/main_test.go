package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/release"
)

func TestReleaseArchiveRunsHostBinaryAndMatchesChecksums(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the executable")
	}
	t.Chdir(filepath.Join("..", ".."))
	output := t.TempDir()
	host := release.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}
	if err := build(t.Context(), "v9.8.7", "2026-11-09 12:00:00", output, []release.Target{host}, true); err != nil {
		t.Fatal(err)
	}
	archive, err := release.ArchiveName("v9.8.7", host.OS, host.Arch)
	if err != nil {
		t.Fatal(err)
	}
	asset, err := release.AssetName(host.OS, host.Arch)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(output, "release")
	checksums := readChecksums(t, filepath.Join(dir, "checksums.txt"))
	if len(checksums) != 2 || checksums[archive] == "" || checksums[asset] == "" {
		t.Fatalf("checksums %v, want the archive and raw binary", checksums)
	}
	for name, sum := range checksums {
		data, err := os.ReadFile(filepath.Join(dir, name)) // #nosec G304 -- The name comes from the test's own checksums file.
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != sum {
			t.Fatalf("%s checksum %s, want %s", name, sum, got)
		}
	}

	executable := "pico"
	files := readArchive(t, filepath.Join(dir, archive))
	if len(files) != 4 || files["LICENSE"].data == nil || files["THIRD_PARTY_NOTICES.md"].data == nil || files["INSTALL.md"].data == nil || files[executable].data == nil {
		t.Fatalf("archive holds %v, want %s, LICENSE, THIRD_PARTY_NOTICES.md, and INSTALL.md", keys(files), executable)
	}
	extracted := filepath.Join(t.TempDir(), executable)
	if err := os.WriteFile(extracted, files[executable].data, 0700); err != nil { // #nosec G306 -- The extracted test binary must be executable.
		t.Fatal(err)
	}
	version, err := exec.CommandContext(t.Context(), extracted, "--version").Output() // #nosec G204 -- Runs the binary this test just built.
	if err != nil || string(version) != "Pico version 9.8.7 2026-11-09 12:00:00\n" {
		t.Fatalf("extracted --version printed %q: %v", version, err)
	}
	if help, err := exec.CommandContext(t.Context(), extracted, "--help").Output(); err != nil || len(help) == 0 { // #nosec G204 -- Runs the binary this test just built.
		t.Fatalf("extracted --help printed %q: %v", help, err)
	}

	before, err := os.ReadFile(filepath.Join(dir, archive)) // #nosec G304 -- The path is inside t.TempDir.
	if err != nil {
		t.Fatal(err)
	}
	if err := build(t.Context(), "v9.8.7", "2026-11-09 12:00:00", output, []release.Target{host}, true); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(filepath.Join(dir, archive)) // #nosec G304 -- The path is inside t.TempDir.
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("rebuilding the same revision produced a different archive")
	}
}

func TestArchivesHoldAnExecutablePico(t *testing.T) {
	t.Chdir(filepath.Join("..", ".."))
	path := filepath.Join(t.TempDir(), "pico.tar.gz")
	if err := writeArchive(path, []byte("binary")); err != nil {
		t.Fatal(err)
	}
	files := readArchive(t, path)
	if string(files["pico"].data) != "binary" {
		t.Fatalf("archive holds %v, want pico", keys(files))
	}
	if mode := files["pico"].mode.Perm(); mode != 0755 {
		t.Fatalf("archive stores pico with mode %o, want 755", mode)
	}
}

func readChecksums(t *testing.T, path string) map[string]string {
	t.Helper()
	file, err := os.Open(path) // #nosec G304 -- The path is inside t.TempDir.
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	sums := map[string]string{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		sum, name, ok := strings.Cut(scanner.Text(), "  ")
		if !ok {
			t.Fatalf("malformed checksum line %q", scanner.Text())
		}
		sums[name] = sum
	}
	return sums
}

type archivedFile struct {
	data []byte
	mode os.FileMode
}

func readArchive(t *testing.T, path string) map[string]archivedFile {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- The path is inside t.TempDir.
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]archivedFile{}
	compressed, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	reader := tar.NewReader(compressed)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return files
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		files[header.Name] = archivedFile{body, header.FileInfo().Mode()}
	}
}

func keys(files map[string]archivedFile) []string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	return names
}

func TestBuildDateUsesSourceDateEpochInUTC(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "1762689600")
	date, err := buildDate(t.Context())
	if err != nil || date != "2025-11-09 12:00:00" {
		t.Fatalf("buildDate(t.Context()) = %q, %v", date, err)
	}
	t.Setenv("SOURCE_DATE_EPOCH", "soon")
	if _, err := buildDate(t.Context()); err == nil {
		t.Fatal("an invalid SOURCE_DATE_EPOCH was accepted")
	}
}
