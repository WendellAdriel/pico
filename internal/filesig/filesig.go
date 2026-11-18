// Package filesig describes a path's state from a stat call, so a cache can tell that the path changed.
package filesig

import (
	"io/fs"
	"os"
	"strconv"
	"strings"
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

// String encodes the Sig compactly; Parse reads it back.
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

// Parse reads a Sig that String wrote.
func Parse(text string) (Sig, bool) {
	fields := strings.Split(text, ":")
	if len(fields) != 7 || len(fields[0]) != 1 {
		return Sig{}, false
	}
	var ints [4]int64
	for i := range ints {
		n, err := strconv.ParseInt(fields[i+1], 36, 64)
		if err != nil {
			return Sig{}, false
		}
		ints[i] = n
	}
	var uints [2]uint64
	for i := range uints {
		n, err := strconv.ParseUint(fields[i+5], 36, 64)
		if err != nil {
			return Sig{}, false
		}
		uints[i] = n
	}
	return Sig{Kind: fields[0][0], Mode: uint32(ints[0]), Size: ints[1], Mtime: ints[2], Ctime: ints[3], Ino: uints[0], Dev: uints[1]}, true // #nosec G115 -- Mode was written from a uint32.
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
