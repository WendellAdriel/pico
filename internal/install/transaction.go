package install

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/WendellAdriel/pico/internal/fsutil"
)

// transaction keeps the package directories an operation replaces or removes in vendor/composer/.pico-tx
// until installed.json records the operation. A journal lists each directory moved aside, so a failed
// operation, or the next run after a crash, can put it back.
type transaction struct {
	dir string
	// installed is the SHA-256 of installed.json before the operation's first move.
	installed string
	moves     []move
	// mu guards count, as downloads name staging paths concurrently.
	mu    sync.Mutex
	count int
}

type journal struct {
	Installed string `json:"installed"`
	Moves     []move `json:"moves"`
}

type move struct {
	Target string `json:"target"`
	Aside  string `json:"aside"`
}

func (t *transaction) journal() string { return filepath.Join(t.dir, "journal.json") }

// openTransaction settles the operation an interrupted run left and removes its staging leftovers.
func openTransaction(composerDir string) (*transaction, error) {
	t := &transaction{dir: filepath.Join(composerDir, ".pico-tx")}
	data, err := os.ReadFile(t.journal())
	switch {
	case err == nil:
		var j journal
		if err := json.Unmarshal(data, &j); err != nil {
			return nil, errors.Join(errors.New("cannot read "+t.journal()), err)
		}
		t.installed, t.moves = j.Installed, j.Moves
		if err := t.settle(); err != nil {
			return nil, err
		}
	case !errors.Is(err, fs.ErrNotExist):
		return nil, err
	}
	return t, os.RemoveAll(t.dir)
}

func (t *transaction) next(prefix string) (string, error) {
	if err := os.MkdirAll(t.dir, 0o777); err != nil {
		return "", err
	}
	t.mu.Lock()
	t.count++
	n := t.count
	t.mu.Unlock()
	return filepath.Join(t.dir, prefix+strconv.Itoa(n)), nil
}

// stage names a fresh staging path, which the caller creates.
func (t *transaction) stage() (string, error) { return t.next("stage-") }

// swap puts stage at path, moving what path held aside.
func (t *transaction) swap(stage, path string) error {
	if err := t.discard(path); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return err
	}
	return os.Rename(stage, path)
}

// discard moves path aside, if it exists.
func (t *transaction) discard(path string) error {
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	aside, err := t.next("old-")
	if err != nil {
		return err
	}
	return t.move(path, aside)
}

// move renames from to to, recording it first so a rollback can undo it.
func (t *transaction) move(from, to string) error {
	if len(t.moves) == 0 {
		t.installed = t.installedDigest()
	}
	t.moves = append(t.moves, move{Target: from, Aside: to})
	data, err := json.Marshal(journal{Installed: t.installed, Moves: t.moves})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(t.dir, 0o777); err != nil {
		return err
	}
	if err := fsutil.SafeFilePutContents(t.journal(), data, 0o666); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o777); err != nil {
		return err
	}
	return os.Rename(from, to)
}

// keep moves what was moved aside from target to to, where commit and close leave it, and forgets the
// move. It reports whether a move from target was pending.
func (t *transaction) keep(target, to string) (bool, error) {
	for i, m := range t.moves {
		if m.Target != target || filepath.Dir(m.Aside) != t.dir {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o777); err != nil {
			return false, err
		}
		if err := os.Rename(m.Aside, to); err != nil {
			return false, err
		}
		t.moves = append(t.moves[:i], t.moves[i+1:]...)
		return true, nil
	}
	return false, nil
}

// pending reports moves that wait for installed.json to record their operation.
func (t *transaction) pending() bool { return len(t.moves) > 0 }

// commit forgets the moves once installed.json records the operation, and deletes what was moved aside.
func (t *transaction) commit() error {
	if len(t.moves) == 0 {
		return nil
	}
	if err := os.Remove(t.journal()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var errs []error
	for _, m := range t.moves {
		if filepath.Dir(m.Aside) == t.dir {
			errs = append(errs, removePath(m.Aside))
		}
	}
	t.moves = nil
	return errors.Join(errs...)
}

// rollback undoes the recorded moves, newest first, replacing anything put in their place.
func (t *transaction) rollback() error {
	for i := len(t.moves) - 1; i >= 0; i-- {
		m := t.moves[i]
		if _, err := os.Lstat(m.Aside); err != nil {
			continue
		}
		if err := removePath(m.Target); err != nil {
			return err
		}
		// An uninstall may have removed the vendor folder once it was empty.
		if err := os.MkdirAll(filepath.Dir(m.Target), 0o777); err != nil {
			return err
		}
		if err := os.Rename(m.Aside, m.Target); err != nil {
			return err
		}
	}
	t.moves = nil
	return os.Remove(t.journal())
}

// settle keeps an unfinished operation that installed.json already records and rolls back any other.
func (t *transaction) settle() error {
	if t.installedDigest() != t.installed {
		return t.commit()
	}
	return t.rollback()
}

func (t *transaction) installedDigest() string {
	data, err := os.ReadFile(filepath.Join(filepath.Dir(t.dir), "installed.json"))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// close settles an operation that did not finish and removes the transaction area. A failed rollback
// keeps the area and its journal for the next run.
func (t *transaction) close() error {
	if len(t.moves) > 0 {
		if err := t.settle(); err != nil {
			return err
		}
	}
	return os.RemoveAll(t.dir)
}
