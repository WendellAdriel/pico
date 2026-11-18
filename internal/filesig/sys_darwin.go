//go:build darwin

package filesig

import (
	"io/fs"
	"syscall"
)

func addSys(s *Sig, info fs.FileInfo) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		s.Ctime = st.Ctimespec.Sec*1e9 + st.Ctimespec.Nsec
		s.Ino, s.Dev = st.Ino, uint64(uint32(st.Dev)) // #nosec G115 -- the device number is only compared.
		if st.Nlink > 1 && info.Mode().IsRegular() {
			// Linking a store file into another project moves the change time of every link to it.
			s.Ctime = 0
		}
	}
}
