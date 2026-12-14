# reinstall

```shell
pico reinstall vendor/package
```

`pico reinstall` removes installed packages from `vendor/` and installs the same versions again. Use it when you edited a package's files in `vendor/` and want the original back, or to switch a package between dist and source with `--prefer-install`. It doesn't resolve anything or change the lock files.

Names match without regard to case, and `*` matches any part of a name. To pick packages by type instead, use `--type`:

```shell
pico reinstall "acme/*"
pico reinstall --type=library
```

Names and `--type` can't be used together. A name that matches no installed package gets a warning, and when nothing matches at all the command exits with code 1.

## Dev mode

The reinstall keeps the dev mode of the last install. After `pico install --no-dev`, the autoloader it writes leaves out `autoload-dev` too.

## Options

| Option | Effect |
| --- | --- |
| `--prefer-install=dist\|source\|auto` | Choose between the dist archive and the source checkout, as [`pico install`](/commands/install) does. `--prefer-dist` and `--prefer-source` do the same. |
| `--no-autoloader` | Leave the autoloader as it is. |
| `-o`, `--optimize-autoloader` | Scan PSR-0 and PSR-4 folders into the class map. |
| `-a`, `--classmap-authoritative` | Load classes from the class map only. Implies `-o`. |
| `--apcu-autoloader`, `--apcu-autoloader-prefix=PREFIX` | Cache class lookups in APCu. |
| `--ignore-platform-req`, `--ignore-platform-reqs` | Leave those requirements out of the autoloader's platform check. |

## When an install fails

If a package fails to install, for example because one of its patches no longer applies, the command stops with the error and Pico puts back the packages it removed, as they were.

## Edited files and the store

Pico installs packages from its [package store](/store). When the store links files into `vendor/` and an edit changed the store's copy too, Pico notices, fetches the package again, and installs the clean copy.

## Scripts

The reinstall runs `pre-install-cmd`, the package event scripts, `pre-autoload-dump`, `post-autoload-dump` and `post-install-cmd`, as Composer 2.11.4 does. `--no-autoloader` skips the autoload scripts with the dump, and `--no-scripts` skips them all.

## Not supported yet

- **Plugins.** See [Plugins](/plugins) for the few things that still stop the command. Pico applies the reinstalled packages' cweagans/composer-patches 2 patches itself.
