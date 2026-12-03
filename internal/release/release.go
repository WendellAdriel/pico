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

// releaseVersion matches a stable tag or a preview tag (a GitHub pre-release): vX.Y.Z-beta.N or -rc.N.
var releaseVersion = lazyregexp.New(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-(beta|rc)\.([1-9][0-9]*))?$`)

func ValidVersion(version string) bool {
	return releaseVersion.MatchString(version)
}

// Prerelease reports whether a valid version is a preview, published as a GitHub pre-release.
func Prerelease(version string) bool {
	return strings.Contains(version, "-")
}

// Compare orders two valid versions, returning -1, 0, or 1. A preview comes before its stable release,
// and beta before rc.
func Compare(a, b string) int {
	left, right := releaseVersion.FindStringSubmatch(a)[1:], releaseVersion.FindStringSubmatch(b)[1:]
	for i := range 3 {
		if result := compareNumbers(left[i], right[i]); result != 0 {
			return result
		}
	}
	// A stable release has no stage and sorts after its previews.
	if left[3] != right[3] {
		switch {
		case left[3] == "":
			return 1
		case right[3] == "":
			return -1
		}
		return strings.Compare(left[3], right[3])
	}
	return compareNumbers(left[4], right[4])
}

// compareNumbers orders decimal strings without leading zeros by value, however long they are.
func compareNumbers(a, b string) int {
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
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
