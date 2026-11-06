package parity

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestEnsurePharRejectsChecksumMismatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("not the pinned phar"))
	}))
	defer server.Close()

	pin := Pin{Version: "9.9.9", PharURL: server.URL, PharSHA256: "0000000000000000000000000000000000000000000000000000000000000000"}
	cacheDir := t.TempDir()

	_, err := EnsurePhar(context.Background(), pin, cacheDir)
	if !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected checksum mismatch, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(cacheDir, "composer-9.9.9.phar")); !os.IsNotExist(statErr) {
		t.Fatalf("a PHAR that failed verification must not be cached")
	}
}

func TestRunFailsWhenTheOracleCannotStart(t *testing.T) {
	oracle := Oracle{PHP: filepath.Join(t.TempDir(), "missing-php"), Phar: "composer.phar"}

	result, err := oracle.Run(context.Background(), t.TempDir(), "--version")
	if err == nil {
		t.Fatal("expected an error when PHP cannot start")
	}
	if result.Ran {
		t.Fatal("a run that never started must not be reported as ran")
	}
}
