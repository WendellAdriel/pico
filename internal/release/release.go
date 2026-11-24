// Package release holds Pico's version and the release file names shared by the CLI, the build tool, and self-update.
package release

import (
	"fmt"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
)

// Version is the next stable release. Release builds embed it; plain go build binaries report "dev".
const Version = "v0.1.0"

const Repository = "WendellAdriel/pico"

// ComposerVersion is the Composer release whose behavior Pico targets (tests/parity/COMPOSER_PIN.json).
const ComposerVersion = "2.11.3"

type Target struct {
	OS, Arch string
}

// Targets are the six release platforms from decision 0006.
var Targets = []Target{
	{"darwin", "amd64"}, {"darwin", "arm64"},
	{"linux", "amd64"}, {"linux", "arm64"},
	{"windows", "amd64"}, {"windows", "arm64"},
}

var stableVersion = lazyregexp.New(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func ValidVersion(version string) bool {
	return stableVersion.MatchString(version)
}

// Compare orders two valid versions numerically, returning -1, 0, or 1.
func Compare(a, b string) int {
	left, right := strings.Split(strings.TrimPrefix(a, "v"), "."), strings.Split(strings.TrimPrefix(b, "v"), ".")
	for i := range left {
		if len(left[i]) != len(right[i]) {
			if len(left[i]) < len(right[i]) {
				return -1
			}
			return 1
		}
		if result := strings.Compare(left[i], right[i]); result != 0 {
			return result
		}
	}
	return 0
}

func AssetName(goos, arch string) (string, error) {
	if !supported(goos, arch) {
		return "", fmt.Errorf("no release binary for %s/%s", goos, arch)
	}
	name := "pico_" + goos + "_" + arch
	if goos == "windows" {
		name += ".exe"
	}
	return name, nil
}

func ArchiveName(version, goos, arch string) (string, error) {
	if !ValidVersion(version) {
		return "", fmt.Errorf("no release archive for version %q", version)
	}
	if !supported(goos, arch) {
		return "", fmt.Errorf("no release archive for %s/%s", goos, arch)
	}
	extension := ".tar.gz"
	if goos == "windows" {
		extension = ".zip"
	}
	return "pico_" + version + "_" + goos + "_" + arch + extension, nil
}

func supported(goos, arch string) bool {
	for _, target := range Targets {
		if target.OS == goos && target.Arch == arch {
			return true
		}
	}
	return false
}
