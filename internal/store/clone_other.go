//go:build !linux && !darwin && !windows

package store

import "io/fs"

func cloneFile(_, _ string, _ fs.FileMode) error { return ErrCloneUnsupported }
