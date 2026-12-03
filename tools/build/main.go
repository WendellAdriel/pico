// Command build cross-compiles Pico for every release platform. With -release it also writes
// byte-identical archives and checksums.txt to dist/release.
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/release"
)

//go:embed INSTALL.md
var installNotes []byte

// Zip cannot store times before 1980, and a fixed time keeps rebuilt archives identical.
var archiveTime = time.Date(1980, time.January, 1, 0, 0, 0, 0, time.UTC)

func main() {
	os.Exit(run())
}

func run() int {
	version := flag.String("version", release.Version, "version embedded in every binary")
	assets := flag.Bool("release", false, "also write release binaries, archives, and checksums to dist/release")
	flag.Parse()
	if !release.ValidVersion(*version) || flag.NArg() != 0 {
		_, _ = fmt.Fprintln(os.Stderr, "usage: go run ./tools/build [-version vMAJOR.MINOR.PATCH[-beta.N|-rc.N]] [-release]")
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	date, err := buildDate(ctx)
	if err == nil {
		err = build(ctx, *version, date, "dist", release.Targets, *assets)
	}
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// buildDate is the HEAD commit time in UTC, or SOURCE_DATE_EPOCH when set, so a rebuild embeds the same date.
func buildDate(ctx context.Context) (string, error) {
	if epoch := os.Getenv("SOURCE_DATE_EPOCH"); epoch != "" {
		seconds, err := strconv.ParseInt(epoch, 10, 64)
		if err != nil {
			return "", fmt.Errorf("SOURCE_DATE_EPOCH: %w", err)
		}
		return time.Unix(seconds, 0).UTC().Format(time.DateTime), nil
	}
	out, err := exec.CommandContext(ctx, "git", "log", "-1", "--format=%ct").Output()
	if err != nil {
		return "", errors.New("the build date comes from the HEAD commit; run inside the Git checkout or set SOURCE_DATE_EPOCH")
	}
	seconds, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return "", fmt.Errorf("read the HEAD commit time: %w", err)
	}
	return time.Unix(seconds, 0).UTC().Format(time.DateTime), nil
}

func build(ctx context.Context, version, date, dist string, targets []release.Target, assets bool) error {
	var checksums strings.Builder
	ldflags := fmt.Sprintf("-X main.version=%s -X 'main.date=%s'", strings.TrimPrefix(version, "v"), date)
	for _, t := range targets {
		output := filepath.Join(dist, "pico_"+t.OS+"_"+t.Arch, executableName(t.OS))
		if assets {
			asset, err := release.AssetName(t.OS, t.Arch)
			if err != nil {
				return err
			}
			output = filepath.Join(dist, "release", asset)
		}
		// #nosec G204 -- Go and the target matrix are fixed, and the version and date are validated first.
		cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-ldflags", ldflags, "-o", output, "./cmd/pico")
		// Pin the settings that change the binary, so the publisher's shell cannot alter a release.
		cmd.Env = append(os.Environ(), "GOOS="+t.OS, "GOARCH="+t.Arch, "CGO_ENABLED=0",
			"GOAMD64=v1", "GOARM64=v8.0", "GOFLAGS=", "GOEXPERIMENT=")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("build %s/%s: %w", t.OS, t.Arch, err)
		}
		if _, err := fmt.Fprintln(os.Stdout, output); err != nil {
			return err
		}
		if !assets {
			continue
		}
		archive, err := packageBinary(version, t, output)
		if err != nil {
			return err
		}
		for _, path := range []string{output, archive} {
			line, err := checksumLine(path)
			if err != nil {
				return err
			}
			checksums.WriteString(line)
		}
	}
	if assets {
		return os.WriteFile(filepath.Join(dist, "release", "checksums.txt"), []byte(checksums.String()), 0o600)
	}
	return nil
}

func executableName(goos string) string {
	if goos == "windows" {
		return "pico.exe"
	}
	return "pico"
}

func packageBinary(version string, t release.Target, binaryPath string) (string, error) {
	name, err := release.ArchiveName(version, t.OS, t.Arch)
	if err != nil {
		return "", err
	}
	binary, err := os.ReadFile(binaryPath)
	if err != nil {
		return "", err
	}
	archive := filepath.Join(filepath.Dir(binaryPath), name)
	if err := writeArchive(archive, t.OS, binary); err != nil {
		return "", fmt.Errorf("package %s/%s: %w", t.OS, t.Arch, err)
	}
	if _, err := fmt.Fprintln(os.Stdout, archive); err != nil {
		return "", err
	}
	return archive, nil
}

type archiveEntry struct {
	name string
	mode os.FileMode
	data []byte
}

func writeArchive(path, goos string, binary []byte) error {
	license, err := os.ReadFile("LICENSE")
	if err != nil {
		return err
	}
	entries := []archiveEntry{
		{executableName(goos), 0o755, binary},
		{"LICENSE", 0o644, license},
		{"INSTALL.md", 0o644, installNotes},
	}
	var data bytes.Buffer
	if goos == "windows" {
		err = writeZip(&data, entries)
	} else {
		err = writeTarGz(&data, entries)
	}
	if err != nil {
		return err
	}
	return os.WriteFile(path, data.Bytes(), 0o600)
}

func writeTarGz(w io.Writer, entries []archiveEntry) error {
	compressed := gzip.NewWriter(w)
	archive := tar.NewWriter(compressed)
	for _, entry := range entries {
		header := &tar.Header{Name: entry.name, Mode: int64(entry.mode), Size: int64(len(entry.data)), ModTime: archiveTime, Format: tar.FormatPAX}
		if err := archive.WriteHeader(header); err != nil {
			return err
		}
		if _, err := archive.Write(entry.data); err != nil {
			return err
		}
	}
	if err := archive.Close(); err != nil {
		return err
	}
	return compressed.Close()
}

func writeZip(w io.Writer, entries []archiveEntry) error {
	archive := zip.NewWriter(w)
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name, Method: zip.Deflate, Modified: archiveTime}
		header.SetMode(entry.mode)
		file, err := archive.CreateHeader(header)
		if err != nil {
			return err
		}
		if _, err := file.Write(entry.data); err != nil {
			return err
		}
	}
	return archive.Close()
}

func checksumLine(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	_, copyErr := io.Copy(hash, file)
	closeErr := file.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	return fmt.Sprintf("%x  %s\n", hash.Sum(nil), filepath.Base(path)), nil
}
