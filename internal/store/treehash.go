package store

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// TreeHash is a package's integrity value: a SHA-256 over every file's relative path and content hash.
// It hashes the extracted files, not the archive, because GitHub may rebuild a zipball with other bytes
// but the same files. File modes are left out: Windows does not keep them, and Composer sets bin modes itself.
func TreeHash(dir string) (string, error) {
	var lines []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if strings.ContainsAny(rel, "\n\x00") {
			return fmt.Errorf("%q: file names with newlines cannot be hashed", rel)
		}
		var sum string
		if d.Type()&fs.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			sum = linkSum(target)
		} else if sum, err = fileSum(path); err != nil {
			return err
		}
		lines = append(lines, treeLine(sum, rel))
		return nil
	})
	if err != nil {
		return "", err
	}
	return hashLines(lines), nil
}

// treeLine is one file's line in a tree hash: its content hash, or "link-" and its target's hash.
func treeLine(sum, rel string) string {
	return sum + " " + rel + "\n"
}

func linkSum(target string) string {
	// Hashing the target keeps every line "<hex> <path>", so a space in a target cannot shift the fields.
	sum := sha256.Sum256([]byte(filepath.ToSlash(target)))
	return "link-" + hex.EncodeToString(sum[:])
}

func hashLines(lines []string) string {
	slices.Sort(lines)
	h := sha256.New()
	for _, line := range lines {
		_, _ = io.WriteString(h, line)
	}
	return "sha256-" + base64.StdEncoding.EncodeToString(h.Sum(nil))
}

func fileSum(path string) (string, error) {
	f, err := os.Open(path) // #nosec G304 -- walking a directory Pico owns.
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
