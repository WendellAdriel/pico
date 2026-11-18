//go:build profile

package main

import (
	"os"
	"runtime/pprof"
)

// startProfile writes a CPU profile to PICO_CPUPROFILE in builds tagged "profile".
func startProfile() func() {
	path := os.Getenv("PICO_CPUPROFILE")
	if path == "" {
		return func() {}
	}
	f, err := os.Create(path) // #nosec G304 -- a developer-chosen output path.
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
