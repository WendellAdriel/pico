//go:build !linux

package benchmarks

// sampleTree needs /proc, so other systems report only the largest process's peak RSS.
func sampleTree(int, bool) (stop func() int64) {
	return func() int64 { return 0 }
}

// launch runs the tool as it is: only Linux carries a parent's memory high-water mark across execve, so the
// largest process's peak RSS comes from wait4.
func launch(argv []string) (wrapped []string, launcher bool, largest func() (int64, error), cleanup func(), err error) {
	return argv, false, nil, func() {}, nil
}
