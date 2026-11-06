package inventory

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/WendellAdriel/pico/tests/parity"
)

// Environment holds what extraction needs: PHP, the verified pinned PHAR, and the Composer source checkout.
type Environment struct {
	Root           string
	PHP            string
	Phar           string
	ComposerSource string
	Pin            parity.Pin
}

// LoadEnvironment resolves the pin and its PHAR. The Composer checkout defaults to ../composer
// beside the repository and can be moved with COMPOSER_SOURCE.
func LoadEnvironment(ctx context.Context) (Environment, error) {
	php, err := exec.LookPath("php")
	if err != nil {
		return Environment{}, fmt.Errorf("PHP is required: %w", err)
	}
	root, pin, err := Pinned()
	if err != nil {
		return Environment{}, err
	}
	phar, err := parity.EnsurePhar(ctx, pin, filepath.Join(root, ".cache", "oracle"))
	if err != nil {
		return Environment{}, err
	}
	source := os.Getenv("COMPOSER_SOURCE")
	if source == "" {
		source = filepath.Join(root, "..", "composer")
	}
	return Environment{Root: root, PHP: php, Phar: phar, ComposerSource: source, Pin: pin}, nil
}

// Pinned returns the repository root and the Composer pin, without PHP or the PHAR.
func Pinned() (string, parity.Pin, error) {
	root, err := parity.RootDir()
	if err != nil {
		return "", parity.Pin{}, err
	}
	pin, err := parity.LoadPin(filepath.Join(root, "tests", "parity", "COMPOSER_PIN.json"))
	return root, pin, err
}
