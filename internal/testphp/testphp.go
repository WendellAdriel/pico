// Package testphp runs PHP snippets against the pinned Composer PHAR, so tests can compare Pico's ports
// with the code they follow. Only tests import it.
package testphp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/WendellAdriel/pico/tests/parity"
)

// Binary is the PHP executable tests use: PICO_TEST_PHP, or php on the PATH.
func Binary() string {
	if php := os.Getenv("PICO_TEST_PHP"); php != "" {
		return php
	}
	return "php"
}

// Phar returns the verified, pinned composer.phar.
func Phar(t *testing.T) string {
	t.Helper()
	root, err := parity.RootDir()
	if err != nil {
		t.Fatal(err)
	}
	pin, err := parity.LoadPin(filepath.Join(root, "tests", "parity", "COMPOSER_PIN.json"))
	if err != nil {
		t.Fatal(err)
	}
	phar, err := parity.EnsurePhar(context.Background(), pin, filepath.Join(root, ".cache", "oracle"))
	if err != nil {
		t.Fatal(err)
	}
	return phar
}

// Composer runs script with Composer's classes loaded from the PHAR. The script reads its input from
// $input, decoded from input as JSON on stdin, and its stdout is decoded into out.
func Composer(t *testing.T, script string, input, out any) {
	t.Helper()
	ComposerEnv(t, script, nil, input, out)
}

// ComposerEnv is Composer with the PHP process started in environ; nil keeps the test's environment.
func ComposerEnv(t *testing.T, script string, environ []string, input, out any) {
	t.Helper()
	encoded, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	prelude := `Phar::loadPhar($argv[1], 'composer.phar'); require 'phar://composer.phar/vendor/autoload.php';
		$input = json_decode(stream_get_contents(STDIN), true);
		`
	cmd := exec.CommandContext(t.Context(), Binary(), "-d", "error_reporting=E_ALL & ~E_DEPRECATED", "-d", "display_errors=stderr", "-r", prelude+script, Phar(t)) // #nosec G204 -- PHP comes from the test environment.
	cmd.Stdin = bytes.NewReader(encoded)
	cmd.Env = environ
	output, err := cmd.Output()
	if err != nil {
		var stderr []byte
		if exit := (*exec.ExitError)(nil); errors.As(err, &exit) {
			stderr = exit.Stderr
		}
		t.Fatalf("php: %v\n%s\n%s", err, output, stderr)
	}
	if err := json.Unmarshal(output, out); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
}
