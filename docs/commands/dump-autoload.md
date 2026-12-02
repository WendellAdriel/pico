# dump-autoload

```shell
pico dump-autoload
```

`pico dump-autoload` writes the autoloader in `vendor/composer` again for the packages already installed, without installing anything. Use it after you change the `autoload` section of `composer.json` or add classes to a class map folder. `pico dumpautoload` does the same.

## Options

| Option | Effect |
| --- | --- |
| `-o`, `--optimize` | Scan PSR-0 and PSR-4 folders into the class map, for production. |
| `-a`, `--classmap-authoritative` | Load classes from the class map only. Implies `--optimize`. |
| `--apcu`, `--apcu-prefix=PREFIX` | Cache class lookups in APCu, under a fixed prefix with `--apcu-prefix`. |
| `--dev`, `--no-dev` | Include or leave out `autoload-dev` and the dev packages. Without either, the dump follows the last install. |
| `--dry-run` | Scan everything and write nothing. |
| `--strict-psr` | Exit with code 1 when a class does not match its PSR-0 or PSR-4 path. Needs `-o` or `-a`. |
| `--strict-ambiguous` | Exit with code 2 when the same class is found in several files. Needs `-o` or `-a`. |

The `optimize-autoloader`, `classmap-authoritative`, `apcu-autoloader` and `strict-psr-autoloader` settings turn on the same behavior as the options.

In a terminal, `pico dump-autoload --optimize` shows what it wrote:

```text
  pico  dump-autoload  vendor/autoload.php

  ╭─ Autoloader ────────────╮
  │ class map     4 classes │
  │ mode          optimized │
  │ dev packages  included  │
  ╰─────────────────────────╯

  ✓ Autoloader generated  ·  5 ms
```

Without `--optimize`, a card suggests `pico dump-autoload --optimize --no-dev` for production. Piped, or with `--no-ansi`, Pico prints Composer's lines.

## Missing packages

When a package that `vendor/composer/installed.json` lists is gone from `vendor/`, Pico warns, still writes the autoloader, and exits with code 1. Run `pico install` to bring the package back.

## Repeated dumps

Pico remembers the last dump for each `vendor/` folder in its [package store](/configuration#pico-s-package-store). When nothing the autoloader depends on has changed, it restores the same files without scanning again, and reports the same class count and warnings.

## Scripts

The dump runs the `pre-autoload-dump` and `post-autoload-dump` scripts, and `post-autoload-dump` is skipped with `--dry-run`. `--no-scripts` skips both. See [Scripts](/scripts).

## Not supported yet

- **Plugins.** See [Plugins](/plugins) for the few things that still stop the command.
