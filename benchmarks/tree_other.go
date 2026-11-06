//go:build !linux

package benchmarks

// sampleTree needs /proc, so other systems report only the largest process's peak RSS.
func sampleTree(int) (stop func() int64) {
	return func() int64 { return 0 }
}
