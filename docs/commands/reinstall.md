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

## Edited files and the store

Pico installs packages from its [package store](/configuration#pico-s-package-store). When the store links files into `vendor/` and an edit changed the store's copy too, Pico notices, fetches the package again, and installs the clean copy.

## Not supported yet

- **Scripts.** A `pre-install-cmd`, `post-install-cmd` or package event script stops the command before it changes `vendor/`. Run with `--no-scripts` to reinstall without them.
- **Plugins.** An installed Composer plugin stops the command too. Run with `--no-plugins`, or turn the plugin off in `allow-plugins`. cweagans/composer-patches 2 doesn't stop it: Pico applies the reinstalled packages' patches itself.
