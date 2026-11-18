//go:build linux

package filesig

import (
	"io/fs"
	"syscall"
)

func addSys(s *Sig, info fs.FileInfo) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		s.Ctime = st.Ctim.Sec*1e9 + st.Ctim.Nsec
		s.Ino, s.Dev = st.Ino, st.Dev
		if st.Nlink > 1 && info.Mode().IsRegular() {
			// Linking a store file into another project moves the change time of every link to it.
			s.Ctime = 0
		}
	}
}
