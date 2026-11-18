//go:build !linux && !darwin

package filesig

import "io/fs"

// addSys adds nothing where the OS has no portable inode or change time: size, mode and mtime remain.
func addSys(*Sig, fs.FileInfo) {}
