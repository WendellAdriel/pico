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

`pico php uninstall 8.4` removes every set of the 8.4 line, and `--set bulk` removes only that set.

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

StaticPHP publishes only the `minimal` set for Intel Macs, and it has no curl, openssl or PDO, which nearly every project needs. So on an Intel Mac, `pico php list` shows the `common` and `bulk` builds as not built for this machine, and Pico keeps using the PHP on your `PATH`, such as one from Homebrew. You can still install a `minimal` build with `--set minimal`.
