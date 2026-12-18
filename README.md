<p align="center">
  <img src="docs/public/icon.png" alt="Pico" width="120">
</p>

<h1 align="center">Pico</h1>

<p align="center">The fast, modern package manager for PHP applications. Compatible with Composer.</p>

<p align="center">
  <a href="https://picophp.dev">Documentation</a> ·
  <a href="https://picophp.dev/getting-started/migrating">Migrating from Composer</a> ·
  <a href="https://picophp.dev/performance">Performance</a>
</p>

## Install

```shell
curl -fsSL https://picophp.dev/install | sh
```

The script downloads the binary for your platform, checks its SHA-256 checksum, and installs it to `~/.local/bin`. Pico runs on Linux and macOS.

## Use it

Run Pico where you run Composer today:

```shell
pico install
pico require monolog/monolog
pico update
pico test
pico php install 8.4
```

## Why Pico

- **Compatible with Composer.** Pico reads and writes `composer.json` and `vendor/` as Composer does, and `composer.lock` when the project keeps one, runs your scripts and Composer plugins, and prints Composer's lines, with Pico's name, when piped or in CI. Any project that uses Composer can use Pico, and switch back any time.
- **Much faster.** A no-op install takes 70 ms where Composer takes 1,035 ms, `dump-autoload -o` 59 ms against 1,038 ms, and an install from the store 168 ms against 1,923 ms. These are medians of five runs on Laravel without its scripts; [Performance](https://picophp.dev/performance) has every scenario and how they were measured.
- **Project files for people.** Keep `composer.json`, or switch to `pico.yaml`, with shorter keys and comments that stay. `pico.lock` is a short YAML lock with a content hash for each package. Pico still writes Composer's files for other tools.
- **Four things Composer doesn't do on its own.** A [store](https://picophp.dev/store) keeps one copy of each package for all your projects, so ten Laravel projects take 286 MB instead of 806 MB and installs work offline. [Workspaces](https://picophp.dev/workspaces) run installs, updates and scripts across the projects of a monorepo. [Patching](https://picophp.dev/commands/patch) applies cweagans/composer-patches patches without the plugin, and `pico patch` and `pico patch-commit` make new ones. A [built-in PHP version manager](https://picophp.dev/php) installs PHP on Linux and macOS and picks the version each project pins.

## Documentation

Everything is at [picophp.dev](https://picophp.dev): installation, guides for CI, scripts, plugins, workspaces and the store, every command, and the [compatibility table](https://picophp.dev/compatibility) with Composer 2.11.4.

## Changelog

See the [changelog](https://picophp.dev/getting-started/changelog) for what changed in each release.

## Contributing

See [CONTRIBUTING.md](.github/CONTRIBUTING.md). To report a vulnerability, follow [SECURITY.md](.github/SECURITY.md).

## License

MIT. See [LICENSE](LICENSE).
