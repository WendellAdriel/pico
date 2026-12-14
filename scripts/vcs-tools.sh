#!/usr/bin/env bash
# Installs the svn, hg, fossil and Perforce tools the VCS tests need: on Debian or Ubuntu the apt packages,
# on macOS arm64 the Homebrew ones, and on both the Helix Core r24.2 Patch 8 (2024.2/3164470) p4 and p4d in
# .cache/tools, checked against pinned SHA-256 sums. The orb setup, the Mac satellite and the CI jobs run it
# from the repository root.
set -euo pipefail

vcs_packages=(subversion mercurial fossil)
case "$(uname -s)/$(uname -m)" in
Linux/x86_64)
	missing=()
	for package in "${vcs_packages[@]}"; do
		dpkg-query -W -f='${Status}' "$package" 2>/dev/null | grep -q 'install ok installed' || missing+=("$package")
	done
	if ((${#missing[@]})); then
		sudo apt-get update -qq
		sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends "${missing[@]}"
	fi
	p4_base=https://filehost.perforce.com/perforce/r24.2/bin.linux26x86_64
	p4_sum=fdd1031127413f21f884a5ef7bd36dc3722f300561f33528bf9863a580e50ca1
	p4d_sum=6936b9996dfac0b1dbef0826b2932d23ca30aa4a11686f57e0d1c44008b2e631
	;;
Darwin/arm64)
	for package in "${vcs_packages[@]}"; do
		brew list --formula "$package" >/dev/null 2>&1 || brew install --quiet "$package"
	done
	p4_base=https://filehost.perforce.com/perforce/r24.2/bin.macosx12arm64
	p4_sum=d5c01d6596a1665cdd432ef539e23216585c2888aa793b4534eed37add2539a2
	p4d_sum=6fcc4dff91ae53449881ebedb21d317c0eeb1a30c4fedc5a6ac4e1f69aa0b7bb
	;;
*)
	echo "vcs-tools.sh supports Linux x86_64 and macOS arm64, not $(uname -s)/$(uname -m)." >&2
	echo "Install svn, hg, fossil, p4 and p4d yourself, or run the tests with PICO_REQUIRE_VCS_TOOLS=0 to skip theirs." >&2
	exit 1
	;;
esac

# matches reports whether the file has the sum. macOS has shasum; its sha256sum takes no GNU options.
matches() {
	[ -f "$2" ] || return 1
	local got
	if [ "$(uname -s)" = Darwin ]; then
		got=$(shasum -a 256 "$2")
	else
		got=$(sha256sum "$2")
	fi
	[ "${got%% *}" = "$1" ]
}

mkdir -p .cache/tools
for tool in p4 p4d; do
	sum=$p4_sum
	[ "$tool" = p4d ] && sum=$p4d_sum
	if ! matches "$sum" ".cache/tools/$tool"; then
		curl --fail --silent --show-error --location --retry 2 --output ".cache/tools/$tool.partial" "$p4_base/$tool"
		if ! matches "$sum" ".cache/tools/$tool.partial"; then
			rm -f ".cache/tools/$tool.partial"
			# Perforce replaces the r24.2 files at the same URL with each patch.
			echo "$p4_base/$tool does not match its pinned SHA-256 sum. If Perforce shipped a new r24.2 patch," >&2
			echo "pin the sums from $p4_base/SHA256SUMS." >&2
			exit 1
		fi
		chmod 0755 ".cache/tools/$tool.partial"
		mv ".cache/tools/$tool.partial" ".cache/tools/$tool"
	fi
done
svn --version --quiet && hg --version --quiet && fossil version && .cache/tools/p4 -V | tail -1
