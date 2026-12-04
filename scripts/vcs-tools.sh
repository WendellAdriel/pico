#!/usr/bin/env bash
# Installs the svn, hg, fossil and Perforce tools the VCS tests need on Debian or Ubuntu: the apt
# packages, and the Helix Core r24.2 p4 and p4d in .cache/tools, checked against Perforce's SHA256SUMS.
# The orb setup and the Linux CI jobs both run it from the repository root.
set -euo pipefail

vcs_packages=(subversion mercurial fossil)
missing=()
for package in "${vcs_packages[@]}"; do
	dpkg-query -W -f='${Status}' "$package" 2>/dev/null | grep -q 'install ok installed' || missing+=("$package")
done
if ((${#missing[@]})); then
	sudo apt-get update -qq
	sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends "${missing[@]}"
fi
p4_base=https://cdist2.perforce.com/perforce/r24.2/bin.linux26x86_64
declare -A p4_sha256=(
	[p4]=8a3293231e0df8dbc414587bfa99372e8f6fb7fc13f4b03532d5f7c1430bb839
	[p4d]=f70b991a2d08a627db17c3cc87346ec3d19fa459a660a43bfc4c5e023792e534
)
mkdir -p .cache/tools
for tool in p4 p4d; do
	if ! echo "${p4_sha256[$tool]}  .cache/tools/$tool" | sha256sum --check --strict --status 2>/dev/null; then
		curl --fail --silent --show-error --location --output ".cache/tools/$tool.partial" "$p4_base/$tool"
		echo "${p4_sha256[$tool]}  .cache/tools/$tool.partial" | sha256sum --check --strict --quiet
		chmod 0755 ".cache/tools/$tool.partial"
		mv ".cache/tools/$tool.partial" ".cache/tools/$tool"
	fi
done
svn --version --quiet && hg --version --quiet && fossil version && .cache/tools/p4 -V | tail -1
