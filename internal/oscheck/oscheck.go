// Package oscheck stops a Windows build, which Pico does not support (decision 0017). Packages with
// Unix-only code import it, so the build fails here with one clear error.
package oscheck
