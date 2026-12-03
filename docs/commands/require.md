# require

```shell
pico require vendor/package
```

`pico require` adds packages to `composer.json`, then updates them into the lock files and installs them. `pico r` and `pico add` do the same.

## Choosing the constraint

Without a constraint, Pico resolves the package first and then writes the constraint Composer recommends for the version it locked. A locked `2.1.3` becomes `^2.1`, and a `0.3.1` becomes `^0.3.1`:

```shell
pico require acme/lib
```

Give a constraint after the name to write it as it is:

```shell
pico require acme/lib:^2.0
pico require "acme/lib 2.0.*"
```

`--fixed` writes the exact version instead, such as `2.1.3`. It works for `require-dev`, or for a `composer.json` with `"type": "project"`.

## Searching for packages

Without package names in an interactive terminal, Pico asks for them. A color terminal searches as you type: pick a result, then confirm its constraint, which starts as the recommended one. An empty search ends the list. Piped input answers Composer's questions instead.

## Where the requirement goes

`--dev` adds the package to `require-dev`. A package already in the other section moves to the one you asked for, with a warning first. In an interactive terminal Pico asks before it moves it, and it offers `--dev` when every package you named is tagged as a development tool.

## Which packages update

A project with a lock updates only the packages you named. Their locked dependencies stay as they are unless you allow them to move:

| Option | Effect |
| --- | --- |
| `-w`, `--with-dependencies` | Also update the named packages' dependencies, except those `composer.json` requires directly. |
| `-W`, `--with-all-dependencies` | Also update those dependencies, the root requirements included. |

Without a lock, or when `composer.json` had no requirements yet, the whole project updates.

## Other options

| Option | Effect |
| --- | --- |
| `--no-update` | Pick the constraint and edit `composer.json` only. |
| `--no-install` | Update the lock files and leave `vendor/` alone. |
| `--update-no-dev` | Update without installing `require-dev` packages. |
| `--sort-packages` | Keep the require section sorted. The `sort-packages` setting does the same. |
| `--dry-run` | Show what would change and write nothing. |

`pico require --help` lists every option. The autoloader, platform and install options work as in [`pico update`](/commands/update).

## When the update fails

If the update cannot resolve the new requirement, Pico puts `composer.json` and the lock files back as they were and exits with code 2. A `composer.json` that `pico require` created is deleted again.

## Not supported yet

- **Picking a similar name.** For a misspelled name, Pico lists the similar names Composer suggests but does not offer to pick one.
- **Plugins.** These work as in [`pico update`](/commands/update#not-supported-yet). When a plugin stops the update, `composer.json` and the lock files are restored.
