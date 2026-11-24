# update

```shell
pico update
```

`pico update` resolves the newest versions your `composer.json` allows, writes the lock files and installs the result. `pico u` and `pico upgrade` do the same. `pico upgrade` updates your dependencies, as in Composer. It never updates Pico itself.

## Updating some packages

List the packages to update. Everything else stays at its locked version:

```shell
pico update acme/lib
pico update "acme/*"
```

A listed package can only move as far as its locked dependencies allow. `-w` also updates its dependencies, except those `composer.json` requires directly, and `-W` updates those too:

```shell
pico update acme/lib -w
```

A constraint after a package name limits this update without changing `composer.json`. The constraint must overlap the one `composer.json` has:

```shell
pico update acme/lib:1.0.*
pico update --with acme/lib:1.0.*
```

## Other options

| Option | Effect |
| --- | --- |
| `--patch-only` | Keep every locked package within its current minor version. |
| `--root-reqs` | Update only the packages `composer.json` requires directly. |
| `--minimal-changes`, `-m` | Change only what the update has to. |
| `--prefer-lowest`, `--prefer-stable` | Pick the lowest versions, or stable versions over unstable ones. |
| `--lock` | Refresh the lock's hash and package metadata without changing versions. |
| `--no-install` | Write the lock files and leave `vendor/` alone. |
| `--no-dev` | Lock `require-dev` packages but don't install them. |
| `--dry-run` | Show what would change and write nothing. |

`pico update --help` lists every option. The autoloader, platform and install options work as in [`pico install`](/commands/install).

## Lock files

An update writes `pico.lock`, and `composer.lock` when `pico.config.yaml` has `composer-lock: true`. A project that had a `composer.lock` before its first Pico run gets that setting automatically. A new project gets `pico.lock` only. See [install](/commands/install#lock-files) for how the two files stay in step.

## Scripts

The update runs the project's `pre-update-cmd`, package, autoload and `post-update-cmd` scripts, as [Scripts](/scripts) lists. `--no-scripts` skips them.

## Not supported yet

- **Security audit.** Composer audits the locked packages after an update. Pico can't yet, so it prints a warning that it skipped the audit. `--no-audit` or `COMPOSER_NO_AUDIT=1` hides the warning.
- **Plugins.** As with install, a plugin in the new lock stops the update before it writes anything. `--no-plugins` lets it go on. Pico applies the patches of cweagans/composer-patches 2 itself, so that plugin doesn't stop it.
- **`--interactive` and `--bump-after-update`.** Both fail before any change. So does an update with the `bump-after-update` setting on.
