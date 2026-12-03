package release

import "testing"

func TestValidVersionAcceptsStableAndPreviewTags(t *testing.T) {
	for _, version := range []string{"v0.1.0", "v1.10.2", "v999999999999999999999999.0.0", "v0.3.0-rc.1", "v0.3.0-beta.12"} {
		if !ValidVersion(version) {
			t.Errorf("rejected version %q", version)
		}
	}
	for _, version := range []string{"dev", "0.1.0", "v01.0.0", "v1.0.0-beta", "v1.0.0-rc.0", "v1.0.0-rc.01", "v1.0.0-alpha.1", "v1.0.0/../../bad", "v1.0"} {
		if ValidVersion(version) {
			t.Errorf("accepted invalid version %q", version)
		}
	}
}

func TestCompareOrdersVersionsNumerically(t *testing.T) {
	for _, pair := range [][2]string{{"v0.2.0", "v0.10.0"}, {"v1.9.99", "v2.0.0"}, {"v0.1.2", "v0.1.10"},
		{"v0.3.0-beta.2", "v0.3.0-rc.1"}, {"v0.3.0-rc.2", "v0.3.0-rc.10"}, {"v0.3.0-rc.10", "v0.3.0"}, {"v0.2.9", "v0.3.0-beta.1"}} {
		if Compare(pair[0], pair[1]) >= 0 || Compare(pair[1], pair[0]) <= 0 || Compare(pair[0], pair[0]) != 0 {
			t.Errorf("wrong order for %v", pair)
		}
	}
}

func TestReleaseFileNamesAreUniquePerTarget(t *testing.T) {
	seen := map[string]bool{}
	for _, target := range Targets {
		asset, err := AssetName(target.OS, target.Arch)
		if err != nil {
			t.Fatal(err)
		}
		archive, err := ArchiveName("v1.2.3", target.OS, target.Arch)
		if err != nil {
			t.Fatal(err)
		}
		extension := ".tar.gz"
		if target.OS == "windows" {
			extension = ".zip"
		}
		if want := "pico_v1.2.3_" + target.OS + "_" + target.Arch + extension; archive != want {
			t.Errorf("archive name %q, want %q", archive, want)
		}
		if seen[asset] || seen[archive] {
			t.Errorf("duplicate release file name for %s/%s", target.OS, target.Arch)
		}
		seen[asset], seen[archive] = true, true
	}
	if len(seen) != 12 {
		t.Errorf("got %d release files, want 12 for six targets", len(seen))
	}
	if asset, _ := AssetName("windows", "arm64"); asset != "pico_windows_arm64.exe" {
		t.Errorf("windows asset %q has no .exe suffix", asset)
	}
	if _, err := ArchiveName("dev", "linux", "amd64"); err == nil {
		t.Error("accepted an unstable archive version")
	}
	if _, err := AssetName("freebsd", "amd64"); err == nil {
		t.Error("accepted an unsupported target")
	}
}

func TestPrereleaseMarksPreviewTags(t *testing.T) {
	if !Prerelease("v0.3.0-rc.1") || !Prerelease("v0.3.0-beta.1") || Prerelease("v0.3.0") {
		t.Error("Prerelease does not tell preview tags from stable ones")
	}
	if _, err := ArchiveName("v0.3.0-rc.1", "linux", "amd64"); err != nil {
		t.Errorf("rejected a preview archive: %v", err)
	}
}
