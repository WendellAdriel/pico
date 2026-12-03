// Package parity runs the pinned Composer release as the reference that Pico is compared against.
package parity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

var ErrChecksumMismatch = errors.New("composer.phar checksum does not match the pin")

// Pin is the Composer release used as the oracle, read from COMPOSER_PIN.json.
type Pin struct {
	Version    string `json:"version"`
	Commit     string `json:"commit"`
	PharURL    string `json:"phar_url"`
	PharSHA256 string `json:"phar_sha256"`
}

func LoadPin(path string) (Pin, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Pin{}, err
	}
	var pin Pin
	if err := json.Unmarshal(data, &pin); err != nil {
		return Pin{}, fmt.Errorf("read %s: %w", path, err)
	}
	return pin, nil
}

// EnsurePhar returns the cached PHAR for the pin, downloading it first if needed.
// A file is cached only after its SHA-256 matches the pin.
func EnsurePhar(ctx context.Context, pin Pin, cacheDir string) (string, error) {
	path := filepath.Join(cacheDir, "composer-"+pin.Version+".phar")
	if data, err := os.ReadFile(path); err == nil {
		if checksum(data) != pin.PharSHA256 {
			return "", fmt.Errorf("%w: cached %s", ErrChecksumMismatch, path)
		}
		return path, nil
	}

	data, err := download(ctx, pin.PharURL)
	if err != nil {
		return "", err
	}
	if checksum(data) != pin.PharSHA256 {
		return "", fmt.Errorf("%w: downloaded from %s", ErrChecksumMismatch, pin.PharURL)
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", err
	}
	// A unique temporary name keeps parallel test packages from reading each other's partial download.
	partial, err := os.CreateTemp(cacheDir, "composer-*.partial")
	if err != nil {
		return "", err
	}
	_, writeErr := partial.Write(data)
	if err := errors.Join(writeErr, partial.Close()); err != nil {
		_ = os.Remove(partial.Name())
		return "", err
	}
	if err := os.Rename(partial.Name(), path); err != nil {
		// On Windows the rename fails while another test package has the PHAR it just placed open.
		_ = os.Remove(partial.Name())
		if cached, readErr := os.ReadFile(path); readErr == nil && checksum(cached) == pin.PharSHA256 {
			return path, nil
		}
		return "", err
	}
	return path, nil
}

func download(ctx context.Context, url string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	response, err := (&http.Client{Timeout: 2 * time.Minute}).Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: %s", url, response.Status)
	}
	return io.ReadAll(io.LimitReader(response.Body, 64<<20))
}

func checksum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Oracle runs Composer with an isolated home, cache, and no interaction.
type Oracle struct {
	PHP  string
	Phar string
	Home string
	Env  []string
	// Stdin is piped to the command, for prompts answered with COMPOSER_TESTS_ARE_RUNNING=1.
	Stdin string
}

type Result struct {
	Ran      bool
	ExitCode int
	Stdout   string
	Stderr   string
	Duration time.Duration
}

func (o Oracle) Run(ctx context.Context, dir string, args ...string) (Result, error) {
	// #nosec G204 -- the PHP binary and PHAR path come from the test setup, not user input.
	cmd := exec.CommandContext(ctx, o.PHP, append([]string{o.Phar}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(o.isolatedEnv(), o.Env...)
	cmd.Stdin = strings.NewReader(o.Stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	started := time.Now()
	err := cmd.Run()
	result := Result{Stdout: stdout.String(), Stderr: stderr.String(), Duration: time.Since(started)}
	if cmd.ProcessState == nil {
		return result, fmt.Errorf("start composer: %w", err)
	}
	result.Ran = true
	result.ExitCode = cmd.ProcessState.ExitCode()
	return result, nil
}

func (o Oracle) isolatedEnv() []string {
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + o.Home,
		"COMPOSER_HOME=" + filepath.Join(o.Home, "composer"),
		"COMPOSER_CACHE_DIR=" + filepath.Join(o.Home, "cache"),
		"COMPOSER_NO_INTERACTION=1",
		"COMPOSER_NO_AUDIT=1",
	}
}

// RootDir returns the repository root, the nearest directory above the working directory with a go.mod.
func RootDir() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("go.mod not found above the working directory")
		}
		dir = parent
	}
}
