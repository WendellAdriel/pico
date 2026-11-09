package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// Config is pico.json: settings only Pico reads. Anything Composer defines stays in composer.json, so the
// two tools never disagree about it.
type Config struct {
	Workspace struct {
		Members []string `json:"members"`
	} `json:"workspace"`
	Lock struct {
		// ComposerLock says whether Pico also writes composer.lock. Pico records it the first time it
		// writes pico.lock: true when the project already had a composer.lock, false otherwise.
		ComposerLock *bool `json:"composer-lock,omitempty"`
	} `json:"lock"`
}

// LoadConfig reads dir/pico.json. A missing file is an empty config; an unknown key is an error, so a
// typo does not silently change nothing.
func LoadConfig(dir string) (Config, error) {
	var config Config
	data, err := os.ReadFile(filepath.Join(dir, "pico.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return config, nil
	}
	if err != nil {
		return config, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&config); err != nil {
		return config, fmt.Errorf("pico.json: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return config, errors.New("pico.json: unexpected data after the JSON object")
	}
	return config, nil
}

// WritesComposerLock reports whether Pico keeps composer.lock up to date for this project.
func (c Config) WritesComposerLock(dir string) bool {
	if c.Lock.ComposerLock != nil {
		return *c.Lock.ComposerLock
	}
	_, err := os.Stat(filepath.Join(dir, "composer.lock"))
	return err == nil
}
