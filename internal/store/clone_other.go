//go:build !linux && !darwin

package store

import "io/fs"

func cloneFile(_, _ string, _ fs.FileMode) error { return ErrCloneUnsupported }
