//go:build profile

package main

import (
	"os"
	"runtime"
	"runtime/pprof"
)

// startProfile writes a CPU profile to PICO_CPUPROFILE and a heap profile to PICO_MEMPROFILE, taken when
// the command ends, in builds tagged "profile".
func startProfile() func() {
	stopCPU := startCPUProfile(os.Getenv("PICO_CPUPROFILE"))
	return func() {
		stopCPU()
		writeHeapProfile(os.Getenv("PICO_MEMPROFILE"))
	}
}

func startCPUProfile(path string) func() {
	if path == "" {
		return func() {}
	}
	f, err := os.Create(path) // #nosec G304 G703 -- a developer-chosen output path.
	if err != nil {
		return func() {}
	}
	if err := pprof.StartCPUProfile(f); err != nil {
		_ = f.Close()
		return func() {}
	}
	return func() {
		pprof.StopCPUProfile()
		_ = f.Close()
	}
}

// writeHeapProfile records every allocation since the start (alloc_space) as well as what is still live.
func writeHeapProfile(path string) {
	if path == "" {
		return
	}
	f, err := os.Create(path) // #nosec G304 G703 -- a developer-chosen output path.
	if err != nil {
		return
	}
	runtime.GC()
	_ = pprof.Lookup("allocs").WriteTo(f, 0)
	_ = f.Close()
}
