# Installation

Pico runs on Linux and macOS, on amd64 and arm64.

## Install with one command

```shell
curl -fsSL https://picophp.dev/install | sh
```

The script downloads the latest release for your platform from GitHub, checks its SHA-256 checksum against the release's `checksums.txt`, and only then replaces any existing `pico`. It installs to `~/.local/bin`.

Set `INSTALL_DIR` to choose another folder, and pass a version such as `v0.1.0` to install that release instead of the latest one:

```shell
curl -fsSL https://picophp.dev/install | INSTALL_DIR=/usr/local/bin sh -s v0.1.0
```

If `~/.local/bin` is not on your `PATH`, add it in your shell's startup file.

The script also creates `~/.pico/bin/php`, the shim that runs the [PHP Pico installs](/php) for each project, and prints the line that puts it on your `PATH`. Set `PICO_SHIM_DIR` to put it in another folder. Pico works without it; you need it only for `php` in your shell to follow `pico php use` and `pico php pin`.

## Download a binary

Each [GitHub release](https://github.com/WendellAdriel/pico/releases) has one binary per platform, `pico_linux_amd64`, `pico_linux_arm64`, `pico_darwin_amd64` and `pico_darwin_arm64`, the same binaries as `.tar.gz` archives, and `checksums.txt`. Check the binary, make it executable, and move it to a folder on your `PATH`:

```shell
sha256sum --check --ignore-missing checksums.txt
chmod +x pico_linux_amd64
mv pico_linux_amd64 ~/.local/bin/pico
```

On macOS, use `shasum -a 256 --check --ignore-missing checksums.txt`. The binaries are not signed, so macOS may block one you downloaded with a browser. Run `xattr -d com.apple.quarantine pico` to allow it.

## Verify a release

When a release is published, a GitHub Actions workflow rebuilds every binary and archive from the release's tag and checks that each one matches the published file byte for byte. It then attests the build provenance of each of them, and each binary gets a second attestation with its SBOM, the list of Go modules built into it. You may check a downloaded file with the [GitHub CLI](https://cli.github.com):

```shell
gh attestation verify pico_linux_amd64 --repo WendellAdriel/pico \
  --signer-workflow WendellAdriel/pico/.github/workflows/release.yml
```

The command passes only when the file's digest matches an attestation that Pico's release workflow signed. To see the SBOM, add `--predicate-type https://cyclonedx.org/bom --format json`. The SBOM lists Go modules only, not the trimmed Composer classes Pico bundles for plugins.

## Requirements

Pico is a Go binary, so it starts without PHP. It uses your PHP to check platform requirements and to run plugins and PHP scripts, and it supports the same PHP versions as Composer 2.11: 7.2.5 and later.

Pico reads zip, tar, gzip and phar archives itself, so it needs no `unzip`. It runs these tools only for the features that need them, as Composer does, and tells you when one is missing:

| Tool | Used for |
|---|---|
| `php` | Platform checks, plugins, PHP scripts and `@php` commands |
| `git` | Packages installed from git source, git repositories, patches from `extra.patches`, `pico patch`, and the root package's version |
| `hg`, `svn`, `fossil`, `p4` | Packages and repositories from Mercurial, Subversion, Fossil and Perforce |
| `tar` with xz support | Packages distributed as `.tar.xz` |
| `unrar` | Packages distributed as `.rar` |

## Check the install

```shell
pico --version
```

In a color terminal it draws the Pico banner, the store cube and the `pico` wordmark, with a box holding the version, build date, and the Composer release Pico targets. When the output is piped or colors are off (`--no-ansi`), it prints one line for scripts, for example `Pico version 0.1.0 2026-11-09 18:00:00`.

## Update Pico

```shell
pico self-update
```

[self-update](/commands/self-update) replaces the binary with the latest release and keeps the old one, so `pico self-update --rollback` brings it back.

## Uninstall Pico

Pico keeps three things outside your projects. Remove the folders first, while `pico` can still print where they are:

```shell
rm -rf "$(pico store path)"
rm -rf "$(pico config --global data-dir)/pico"
rm "$(command -v pico)"
```

- **The store**, with the package files, the PHP runtime for plugins and the cached PHP facts: `~/.local/share/pico/store` on Linux (`$XDG_DATA_HOME/pico/store` when set), `~/Library/Application Support/pico/store` on macOS, or `PICO_STORE_DIR`. The empty `pico` folder around the default store stays, and you can delete it too.
- **Pico's folder in Composer's data directory**, with the self-update backups and the record of the global config it wrote.
- **The binary**, `~/.local/bin/pico` unless you set `INSTALL_DIR`.

If you converted your global settings with `pico config --global --convert`, `config.yaml` and `auth.yaml` in Composer's home are Pico's too. Composer keeps reading `config.json` and `auth.json`, which Pico kept in step, so you can delete the YAML files. Remove the bash completion file if you installed one. To take a project back to Composer, see [Going back to Composer](/getting-started/migrating#going-back-to-composer).

## Build from source

You need Go 1.27.5 or later and Git.

```shell
git clone https://github.com/WendellAdriel/pico.git
cd pico
make build
./bin/pico --version
```

`make build` writes the binary to `bin/pico`. Copy it to a folder on your `PATH`. A source build reports its version as `dev`. `go run ./tools/build` builds release-style binaries for Linux and macOS into `dist/`, with the version and the commit date embedded.
