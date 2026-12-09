# Installation

Pico has no published release yet. Until the first one, build it from source.

## Build from source

You need Go 1.27.3 or later and Git.

```shell
git clone https://github.com/WendellAdriel/pico.git
cd pico
make build
./bin/pico --version
```

`make build` writes the binary to `bin/pico`. Copy it to a folder on your `PATH`, for example `~/.local/bin`.

A plain build reports its version as `dev`. `go run ./tools/build` builds release-style binaries for Linux and macOS into `dist/`, with the version and the commit date embedded.

## Install a release

Once releases are published, the install scripts download the binary for your platform, check its SHA-256 checksum against the release's `checksums.txt`, and only then replace any existing `pico`.

On Linux, macOS, and WSL:

```shell
curl -fsSL https://raw.githubusercontent.com/WendellAdriel/pico/main/scripts/install.sh | sh
```

The script installs to `~/.local/bin`. Set `INSTALL_DIR` to choose another folder, and pass a version such as `v0.1.0` to install that release instead of the latest one.

Pico runs on Linux and macOS. It doesn't support Windows, so on Windows install and run it inside WSL.

Pico is a Go binary, so it starts without PHP. It uses your PHP to check platform requirements and to run plugins and PHP scripts, and it supports the same PHP versions as Composer 2.11: 7.2.5 and later.

The binaries are not signed. macOS may block a binary downloaded with a browser.

## Check the install

```shell
pico --version
```

In a color terminal it draws the Pico banner, the store cube and the `pico` wordmark, with a box holding the version, build date, and the Composer release Pico targets. When the output is piped or colors are off (`--no-ansi`), it prints one line for scripts, for example `Pico version 0.1.0 2026-11-09 18:00:00`.
