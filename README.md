# Pico

Pico is a Composer-compatible package manager for PHP, written in Go. Its goal is to read and write `composer.json`, `composer.lock`, and `vendor/` the way Composer 2.11.2 does, so a project can switch between the two. No command does that yet: see the status below.

## Status

Pico is in early development and has no release yet. It has Composer's full command line (`list`, `help`, and every global option) and `pico config`. Other commands stop with a "not implemented" error. Keep using Composer for real projects for now.

## Install

Build from source with Go 1.27.3 or later:

```shell
git clone https://github.com/WendellAdriel/pico.git
cd pico
make build
./bin/pico --version
```

## Usage

```shell
pico list
pico help install
pico config --list
pico list --format=json
```

## Documentation

The full documentation, including what Pico supports today, is at https://pico.wendelladriel.com.

## License

MIT. See [LICENSE](LICENSE).
