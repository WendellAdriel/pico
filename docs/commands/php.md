# php

```shell
pico php <action> [<args>...]
```

`pico php` installs StaticPHP's prebuilt PHP binaries and manages their settings. [PHP versions](/php) explains the builds, the extension sets and the settings files. Composer has no such command.

| Action | What it does |
| --- | --- |
| `list [--installed\|--uninstalled]` | Shows the installed builds and the ones you can install on this machine. |
| `install <version> [--set <set>]` | Installs the newest patch of a version line, such as `8.4`. |
| `uninstall <version> [--set <set>]` | Removes a version line's builds, or one set's. |
| `use <version>\|system [--set <set>]` | Chooses the PHP for every project that pins none. |
| `pin <version> [--set <set>]` | Chooses the PHP for this project, in `pico.config.yaml`. `--unset` removes it. |
| `info [<version>] [--set <set>]` | Shows a build: its binary, size and extensions. |
| `ini [<key> [<value>]]` | Shows or changes the `php.ini` every build reads. |

`--set` takes `common` (the default), `bulk` or `minimal`.

On a color terminal, Pico draws a report. Piped, or with `--no-ansi`, it prints plain lines that scripts can read.

## list

```shell
pico php list
pico php list --installed
```

Without a filter, `list` asks StaticPHP's index for the newest build of each version line and set. With `--installed`, it lists the builds on disk even without the network. Piped, it prints one row per build:

```text
version set     patch  status    used by path
8.4     common  8.4.28 installed -       /home/me/.local/share/pico/php/common/8.4.28
8.5     common  8.5.13 available -       -
```

The status is `installed`, `update` when the index has a newer patch of an installed line, or `available`.

## install

```shell
pico php install 8.4
pico php install 8.4 --set bulk
```

`install` downloads the newest patch of the line, checks its SHA-256 against StaticPHP's index and unpacks it. A download that doesn't match is deleted, nothing is installed, and the command exits with code 1. When the line is already installed at an older patch, `install` moves it to the newest one and removes the older patch. A build already in Pico's cache folder installs without a download.

## uninstall

```shell
pico php uninstall 8.4
pico php uninstall 8.4 --set bulk
```

Without `--set`, `uninstall` removes every set of the line. It refuses to remove the global PHP or the build the current project pins, and removes nothing.

## use

```shell
pico php use 8.4
pico php use 8.4 --set bulk
pico php use system
```

`use` saves the global choice, which every project that pins no PHP runs. The build must be installed. `system` removes the choice, so Pico runs the `php` on your `PATH` again.

## pin

```shell
pico php pin 8.3
pico php pin 8.4 --set bulk
pico php pin --unset
```

`pin` writes `php` and, with `--set`, `php-set` to `pico.config.yaml` in the current folder, keeping its other lines and comments. Without `--set` it removes `php-set`, so the pin means the `common` set. The build doesn't need to be installed yet: the next command asks to download it. `--unset` removes both keys. [PHP versions](/php#choose-the-php-a-project-runs) explains the order in which Pico looks for a choice.

## info

```shell
pico php info 8.4
pico php info 8.5 --set bulk
```

For an installed build, `info` runs `php -m` and lists every extension it loads. For a build that isn't installed, it lists the extensions StaticPHP's build list names, which may miss a few the build adds on its own.

## ini

```shell
pico php ini
pico php ini memory_limit 512M
pico php ini --unset memory_limit
pico php ini --edit
pico php ini --all
```

Without arguments, `ini` shows the settings `php.ini` and the `conf.d` files set:

```text
  pico  php  ini

  ╭─ Settings ─────────────────────────────────────────────╮
  │ memory_limit  1G                                       │
  ╰────────────────────────────────────────────────────────╯

  ╭─ Files ────────────────────────────────────────────────╮
  │ php.ini       ~/.local/share/pico/php/php.ini          │
  │ conf.d        ~/.local/share/pico/php/conf.d/  0 files │
  ╰────────────────────────────────────────────────────────╯
```

With a key and a value, it saves the setting to `php.ini`, replacing the key's line and keeping your comments. Pico refuses a key no installed build knows and a value PHP rejects when it starts, and leaves `php.ini` unchanged; both exit with code 1. `--unset` removes a key, `--edit` opens `php.ini` in `$EDITOR`, and `--all` lists every setting the build uses, grouped by extension, with your values marked.
