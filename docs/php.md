# PHP versions

Composer runs on whatever PHP it finds. Pico can also install PHP for you: `pico php install 8.4` downloads a prebuilt PHP binary from [StaticPHP](https://static-php.dev), checks it, and keeps it next to any other versions you install. Nothing else on the machine needs to change, and no package manager or compiler is involved.

Pico builds on Linux (x86_64 and arm64) and on Apple Silicon Macs. Intel Macs get only the smallest set of extensions, so Pico keeps using the PHP on your `PATH` there ([Intel Macs](#intel-macs)).

## Install a version

Name a version line, such as `8.4`. Pico installs the newest patch StaticPHP publishes for it:

```shell
pico php install 8.4
```

StaticPHP builds 8.2, 8.3, 8.4 and 8.5. Each download is checked against the SHA-256 that StaticPHP's index publishes. A download that doesn't match is deleted, and nothing is installed. Verified downloads stay in Pico's cache folder, so installing the same build again needs no network.

Running `pico php install 8.4` again later moves the line to the newest patch and removes the older one. When the newest patch is already installed, nothing changes.

[`pico php list`](/commands/php#list) shows what is installed and what you can install:

```text
  pico  php  list  linux-x86_64

  ╭─ Installed ───────────────────────────────────────────────────╮
  │ 8.4  common   8.4.28    ~/.local/share/pico/php/common/8.4.28 │
  ╰───────────────────────────────────────────────────────────────╯

  ╭─ Available ───────────────────────────────────────────────────╮
  │ 8.5  common   8.5.13    14.6 MB                               │
  │ 8.5  bulk     8.5.13    33.2 MB                               │
  │ 8.4  bulk     8.4.28    32.3 MB                               │
  │ …                                                             │
  ╰───────────────────────────────────────────────────────────────╯
```

## Choose the PHP a project runs

An installed build does nothing until you choose it. Choose one for every project, or pin one in a project:

```shell
pico php use 8.4                # every project that pins none
pico php pin 8.3                # this project, in pico.config.yaml
pico php pin 8.4 --set bulk     # this project, with the bulk set
pico php pin --unset            # remove the pin
pico php use system             # back to the php on your PATH
```

`pico php pin` writes `php` and `php-set` to the project's [`pico.config.yaml`](/files#pico-config-yaml), so everyone who clones the project runs the same PHP. Commit it with the project.

To decide which PHP runs, Pico looks in this order and takes the first that names a version:

1. `PHP_BINARY`, when you set it. It always wins, as it does for Composer.
2. The nearest folder, the current one or a parent, whose `pico.config.yaml` sets `php` or that has a `.php-version` file. In one folder, `pico.config.yaml` wins. `.php-version` is the file other version managers read too, and it holds a version such as `8`, `8.3` or `8.3.13`; a value Pico can't install, such as `system`, chooses nothing.
3. The global choice that `pico php use` saves.
4. The `php` on your `PATH`, past the shim.

The set resolves the same way on its own, so `php-set: bulk` alone keeps the global version and changes only the set. A version such as `8.3.13` runs the installed 8.3 build, since Pico keeps one patch per line.

Every command Pico runs uses the chosen PHP: the platform check, `@php` scripts, `PHP_BINARY` in scripts, plugins, and a bare `php` line in a script, since the build's folder comes first on the script's `PATH`. A script that changes to another project keeps this PHP for its own `php` lines; a `pico` command it runs there resolves that project's choice. Commands that run no PHP, such as `pico --version`, `pico config` and `pico clear-cache`, ignore the choice. [`pico diagnose`](/commands/diagnose) shows the PHP it found and what chose it.

### php in your shell

`php` in a terminal, an editor or a tool such as PHPUnit runs the same PHP as Pico when the `php` shim comes first on your `PATH`. The install script creates the shim, `~/.pico/bin/php`, and prints the line to add to your shell profile:

```shell
export PATH="$HOME/.pico/bin:$PATH"
```

`pico php install` and `pico php use` create the shim too when it's missing, and `PICO_SHIM_DIR` puts it in another folder. The shim is a link to `pico`. Started as `php`, Pico resolves the PHP for the current folder in the order above and runs it with every argument, so `php artisan` in a pinned project runs the pinned build, and `cd` to another project switches PHP with no other step. A shell that is already open sees `pico php use` at once, since the shim decides on each run; a running process such as `php -S` keeps the PHP it started with. In an editor, point the PHP interpreter setting at `~/.pico/bin/php`.

The shim never downloads PHP and never asks. When the chosen build isn't installed, or no PHP is chosen and the only `php` commands on your `PATH` are links to Pico, it prints what to install and exits with code 127, as a shell does for a missing command.

### A build that isn't installed

Pico never downloads PHP on its own. When the chosen build isn't installed, Pico asks on a terminal, showing the download size. With `--no-interaction`, in CI or piped, it stops with the command that installs it:

```text
  ╭─ ✗ PHP 8.4 · bulk is not installed ───────────────────────────────────────╮
  │ pico.config.yaml pins it. Pico downloads PHP only when you ask, and it    │
  │ could not ask here (no terminal, or --no-interaction).                    │
  │                                                                           │
  │ Try                                                                       │
  │ › pico php install 8.4 --set bulk then run this command again             │
  ╰───────────────────────────────────────────────────────────────────────────╯
```

In CI, run `pico php install` before `pico install`.

### require.php and config.platform

Before resolving, Pico checks the chosen build against the project's `require.php`. A build outside it, such as PHP 8.3 for `"php": "^8.4"`, stops the command. `--ignore-platform-reqs` and `--ignore-platform-req=php` skip this check, as they skip the requirement for the resolver. When `config.platform.php` names another minor line than the build, Pico warns, since the lock is built for one PHP and runs on the other.

When the resolver fails on a missing extension, such as `ext-intl` with the `common` set, Pico's error names a set that has it, such as `pico php pin 8.4 --set bulk`. Piped output keeps Composer's text.

## Extension sets

The builds are static binaries, so PHP can't load extensions at runtime. Each build comes with a fixed set of extensions. StaticPHP publishes three sets, and you choose one with `--set`:

| Set | Download | What it has |
| --- | --- | --- |
| `common` (the default) | about 14 MB | What most Laravel and Symfony projects need: curl, openssl, mbstring, PDO with MySQL, PostgreSQL and SQLite, gd, zip, redis, apcu and more. No intl, sodium, OPcache or readline. |
| `bulk` | about 33 MB | Everything in `common` except `pdo_sqlite` and `pdo_pgsql`, plus intl, sodium, OPcache, readline, mysqli, imagick, xsl, swoole and more. |
| `minimal` | about 3 MB | mbstring, iconv, filter, tokenizer, phar, pcntl and posix only. No curl, openssl or PDO. |

```shell
pico php install 8.4 --set bulk
```

Sets of the same version install side by side, so `common` and `bulk` 8.4 can both be on disk. [`pico php info`](/commands/php#info) lists the extensions of a build. No set has Xdebug or PCOV, since StaticPHP doesn't build them.

## Where builds live

Each build is one `php` binary in Pico's data folder: `~/.local/share/pico/php/<set>/<version>/php` on Linux (or under `$XDG_DATA_HOME`), and `~/Library/Application Support/pico/php/<set>/<version>/php` on macOS. Downloads are kept in Pico's cache folder, under `php/`, which `pico clear-cache` empties.

`pico php uninstall 8.4` removes every set of the 8.4 line, and `--set bulk` removes only that set. It refuses to remove the global PHP, or the one the current project pins.

## PHP settings

Pico adds no PHP settings of its own, so PHP's defaults apply: `memory_limit` is 128M, for example. Every build Pico installs reads one shared `php.ini` and the `.ini` files in the `conf.d` folder next to it, in Pico's PHP folder. A patch upgrade keeps your settings, because they don't live in the build's folder. A build never reads the system's `php.ini` or the `conf.d` folder that official Docker images fill.

[`pico php ini`](/commands/php#ini) shows and changes these settings:

```shell
pico php ini                          # the settings you changed
pico php ini memory_limit 512M        # set one
pico php ini --unset memory_limit     # back to PHP's default
pico php ini --edit                   # open php.ini in your editor
pico php ini --all                    # every setting PHP uses, and its value
```

Before saving a setting, Pico checks it against the builds you installed. A key no build knows, such as `memroy_limit`, is refused with the closest match. A value PHP rejects when it starts, such as `memory_limit 1X`, puts `php.ini` back as it was and shows PHP's message. A key from an extension none of your builds has, such as `xdebug.mode`, is saved with a warning.

PHP reads the `conf.d` files after `php.ini`, so a key set in both takes its value from `conf.d`. `pico php ini` shows which file each setting comes from, and warns when you set a key that a `conf.d` file overrides.

## Intel Macs

StaticPHP publishes only the `minimal` set for Intel Macs, and it has no curl, openssl or PDO, which nearly every project needs. So on an Intel Mac, `pico php list` shows the `common` and `bulk` builds as not built for this machine, and Pico keeps using the PHP on your `PATH`, such as one from Homebrew, even when a project pins a version without a set. To run a `minimal` build there, install it with `--set minimal` and name the set, in the pin (`pico php pin 8.4 --set minimal`) or in the global choice (`pico php use 8.4 --set minimal`, which then applies to every project's pin).
