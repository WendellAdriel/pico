// Package filesig describes a path's state from a stat call, so a cache can tell that the path changed.
package filesig

import (
	"io/fs"
	"os"
	"strconv"
)

// Sig is what a stat call says about a path, enough to notice that it changed: its kind, mode, size and
// times, plus its inode and device where the OS reports them.
type Sig struct {
	// Kind is 'f' for a regular file, 'd' for a folder, 'o' for anything else and '-' for a path that
	// cannot be stat'ed.
	Kind               byte
	Mode               uint32
	Size, Mtime, Ctime int64
	Ino, Dev           uint64
}

// Missing is the Sig of a path that cannot be stat'ed.
var Missing = Sig{Kind: '-'}

// Of is the Sig of a stat result.
func Of(info fs.FileInfo) Sig {
	kind := byte('o')
	switch {
	case info.Mode().IsRegular():
		kind = 'f'
	case info.IsDir():
		kind = 'd'
	}
	s := Sig{Kind: kind, Mode: uint32(info.Mode()), Size: info.Size(), Mtime: info.ModTime().UnixNano()}
	addSys(&s, info)
	return s
}

// String encodes the Sig compactly, as a comparison key.
func (s Sig) String() string {
	b := make([]byte, 0, 64)
	b = append(b, s.Kind)
	for _, n := range []int64{int64(s.Mode), s.Size, s.Mtime, s.Ctime} {
		b = strconv.AppendInt(append(b, ':'), n, 36)
	}
	for _, n := range []uint64{s.Ino, s.Dev} {
		b = strconv.AppendUint(append(b, ':'), n, 36)
	}
	return string(b)
}

// Executable names the running binary by its path and state, so a cache can tell another build made it.
func Executable() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	info, err := os.Stat(exe)
	if err != nil {
		return exe
	}
	return exe + "\x00" + Of(info).String()
}
