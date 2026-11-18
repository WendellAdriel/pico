# remove

```shell
pico remove vendor/package
```

`pico remove` drops packages from `composer.json`, then updates the lock files and `vendor/` without them. `pico rm` and `pico uninstall` do the same.

Names match without regard to case, and `*` matches any part of a name:

```shell
pico remove "acme/*"
```

## Which section

Without `--dev`, Pico removes from `require`. With it, from `require-dev`. A package that is only in the other section is reported, and an interactive terminal asks whether to remove it from there. Without that confirmation the package stays, and `pico remove` exits with code 2 because the package is still installed.

## Dependencies

The removed packages' dependencies leave the lock too when nothing else needs them. To keep them locked, use `--no-update-with-dependencies`. With `-W`, the removed packages' dependencies that `composer.json` requires directly may update too.

## Unused packages

```shell
pico remove --unused
```

`--unused` removes the locked packages that no requirement in `composer.json` reaches, directly or through other packages. It needs a lock file.

## Other options

| Option | Effect |
| --- | --- |
| `--no-update` | Edit `composer.json` only. |
| `--no-install` | Update the lock files and leave `vendor/` alone. The package is still installed, so the command exits with code 2, as Composer does. |
| `--update-no-dev` | Update without installing `require-dev` packages. |
| `--dry-run` | Show what would change and write nothing. |

Removing a package also removes its entry from the `allow-plugins` setting. `pico remove --help` lists every option.

## When the update fails

If the update fails, Pico puts `composer.json` back as it was.

## Not supported yet

The security audit, scripts and plugins work as in [`pico update`](/commands/update#not-supported-yet). When scripts or plugins stop the update, `composer.json` is restored.
