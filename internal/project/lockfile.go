package project

import (
	"errors"
	"os"

	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// lockFile is the composer.lock data Composer's Locker reads and writes. Reads come from the lock
// decision 0002 chose, and writes publish pico.lock, plus composer.lock when lock.composer-lock is on.
type lockFile struct {
	p    *Project
	data *phpjson.Array
}

func (f *lockFile) Exists() bool { return f.data != nil }

func (f *lockFile) Read() (*phpjson.Array, error) {
	if f.data == nil {
		return nil, errors.New("No lockfile found. Unable to read locked packages")
	}
	return f.data, nil
}

func (f *lockFile) Write(data *phpjson.Array) error {
	indent := jsonfile.DefaultIndent
	if current, err := os.ReadFile(f.p.Paths.ComposerLock); err == nil {
		indent = jsonfile.DetectIndenting(string(current))
	}
	encoded, err := jsonfile.Encode(data, indent)
	if err != nil {
		return err
	}
	composerLock := []byte(encoded + "\n")
	picoLock, err := lock.Import(composerLock)
	if err != nil {
		return err
	}
	picoLock.KeepIntegrity(f.p.Lock.Lock)
	written := composerLock
	if !f.p.Lock.WritesComposerLock {
		written = nil
	}
	if err := lock.Save(f.p.Paths, &picoLock, written); err != nil {
		return err
	}
	f.p.Lock.Lock, f.p.Lock.Imported, f.data = picoLock, false, data
	return nil
}
