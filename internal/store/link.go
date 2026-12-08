package store

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/WendellAdriel/pico/internal/filesig"
	"github.com/WendellAdriel/pico/internal/fsutil"
)

// sealEpoch and sealSpan bound the sealed times: whole even seconds between 1980 and 2020, which every
// filesystem stores exactly and no tool takes for a time in the future.
var (
	sealEpoch = time.Date(1980, 1, 2, 0, 0, 0, 0, time.UTC)
	sealSpan  = uint64(40 * 365 * 24 * 3600 / 2)
)

// sealTime is the modification time a store file with this SHA-256 carries. It comes from the hash, so a
// write through a hardlink, which moves the time to now, shows on a stat, and two different files are
// unlikely to share a time that PHP's opcache would mistake for no change.
func sealTime(sum string) time.Time {
	raw, err := hex.DecodeString(sum)
	if err != nil || len(raw) < 8 {
		return sealEpoch
	}
	offset := binary.BigEndian.Uint64(raw) % sealSpan
	return sealEpoch.Add(time.Duration(offset*2) * time.Second) // #nosec G115 -- below 2^31 seconds.
}

func seal(path, sum string) error {
	at := sealTime(sum)
	return os.Chtimes(path, at, at)
}

// published is when a store file arrived: sealing sets its mtime in the past, so the later of its mtime
// and its change time.
func published(info fs.FileInfo) time.Time {
	sig := filesig.Of(info)
	return time.Unix(0, max(sig.Mtime, sig.Ctime))
}

// linkFile hardlinks a store file into a project. Executable files are copied instead, because the store
// keeps every file at 0644. A filesystem that cannot link reports ErrCloneUnsupported, so the caller
// copies, as for a clone.
func linkFile(src, dst string, perm fs.FileMode) error {
	if perm&0o111 != 0 {
		return copyFile(src, dst, perm, true)
	}
	err := os.Link(src, dst)
	var linkErr *os.LinkError
	if errors.As(err, &linkErr) && isLinkUnsupported(linkErr.Err) {
		return ErrCloneUnsupported
	}
	return err
}

func isLinkUnsupported(err error) bool {
	return errors.Is(err, syscall.EXDEV) || errors.Is(err, syscall.EMLINK) || errors.Is(err, syscall.EPERM) ||
		errors.Is(err, errors.ErrUnsupported)
}

// LinkCheck says what CheckLinkable found.
type LinkCheck struct {
	// Repaired counts files whose mode or time a project changed but whose content held.
	Repaired int
	// Evicted is true when a file's content changed or vanished: the changed files and the package's index
	// are gone from the store, so the package must be fetched again.
	Evicted bool
}

// CheckLinkable makes sure every store file of the entry still holds what the store put there, before a
// hardlink shares it with another project. A file whose stat still shows its seal is trusted. Any other
// is hashed: when its content held, its mode and seal are restored; otherwise it leaves the store with the
// entry's index.
func (s *Store) CheckLinkable(entry *Entry, workers int) (LinkCheck, error) {
	var repaired atomic.Int64
	var evicted atomic.Bool
	err := parallel(len(entry.Files), workers, func(i int) error {
		f := entry.Files[i]
		if f.Link != "" {
			return nil
		}
		path := s.filePath(f.SHA256)
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			evicted.Store(true)
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() && info.Mode().Perm() == 0o644 && info.Size() == f.Size && info.ModTime().Equal(sealTime(f.SHA256)) {
			return nil
		}
		sum, err := fsutil.HashFile(path, sha256.New())
		if err != nil {
			return err
		}
		if sum != f.SHA256 || !info.Mode().IsRegular() {
			evicted.Store(true)
			return os.Remove(path)
		}
		repaired.Add(1)
		if err := os.Chmod(path, 0o644); err != nil {
			return err
		}
		return seal(path, f.SHA256)
	})
	check := LinkCheck{Repaired: int(repaired.Load()), Evicted: evicted.Load()}
	if err != nil || !check.Evicted {
		return check, err
	}
	index, err := s.packagePath(entry.ID())
	if err != nil {
		return check, err
	}
	if err := os.Remove(index); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return check, err
	}
	return check, nil
}
