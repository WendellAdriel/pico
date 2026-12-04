# Pico in CI

A CI job installs exactly what the lock files say, from a cache, without reaching the network. Pico does it in two steps: a prefetch that fills the cache while the network is available, and an offline install that only reads it.

```shell
pico install --frozen --download-only --no-scripts
pico install --frozen --offline
```

`--frozen` installs the lock as it is and never rewrites it. `--download-only` puts every locked package into the [package store](/configuration#pico-s-package-store) and leaves `vendor/` alone. `--offline` installs from the store and caches only, and fails before changing anything when one of them is missing.

The prefetch adds `--no-scripts` because `--download-only` still runs `pre-install-cmd` and `post-install-cmd`, as Composer does, and a script that needs `vendor/` fails there. Your scripts run in the offline install.

## GitHub Actions

```yaml
name: tests

on: [push, pull_request]

jobs:
  tests:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7

      - uses: shivammathur/setup-php@v2
        with:
          php-version: '8.4'

      - name: Install Pico
        run: |
          curl -fsSL https://raw.githubusercontent.com/WendellAdriel/pico/main/scripts/install.sh | sh
          echo "$HOME/.local/bin" >> "$GITHUB_PATH"

      - name: Find Pico's caches
        id: pico
        run: |
          echo "store=$(pico store path)" >> "$GITHUB_OUTPUT"
          echo "cache=$(pico config cache-dir)" >> "$GITHUB_OUTPUT"
          echo "vcs=$(pico config cache-vcs-dir)" >> "$GITHUB_OUTPUT"

      - uses: actions/cache@v6
        with:
          path: |
            ${{ steps.pico.outputs.store }}
            ${{ steps.pico.outputs.cache }}/patches
            ${{ steps.pico.outputs.vcs }}
          key: pico-${{ runner.os }}-${{ runner.arch }}-${{ hashFiles('pico.lock', 'composer.lock', 'patches.lock.json') }}
          restore-keys: pico-${{ runner.os }}-${{ runner.arch }}-

      - name: Prefetch packages
        run: pico install --frozen --download-only --no-scripts

      - name: Install
        run: pico install --frozen --offline

      - run: vendor/bin/phpunit
```

On a cache hit the prefetch finds every package in the store and downloads nothing. After a lock change, the restore key brings back the closest older cache, and the prefetch downloads only what changed.

Until Pico's first release, build it from source in the install step instead (see [Installation](/getting-started/installation)).

## What to cache

| Path | When | How to find it |
| --- | --- | --- |
| The package store | Always | `pico store path` |
| The patches cache | The project applies patches from URLs | `pico config cache-dir`, then `patches/` |
| The git mirrors | A package installs from git source | `pico config cache-vcs-dir` |

Packages installed from git source need their locked commit in the git mirror, which the prefetch fills. Packages from other version control systems (hg, svn, fossil, perforce) always need the network, so an offline install fails on them.

Don't cache `vendor/`. The offline install rebuilds it from the store and runs your scripts and plugins as part of the job.

## The cache key

Use `pico-<os>-<arch>-` followed by a hash of `pico.lock`, `composer.lock` and `patches.lock.json`, and the same prefix without the hash as the restore key. The store holds package files, not anything PHP builds, and each store format lives in its own folder, so leave the PHP and Pico versions out of the key. Never put a credential in a key: the store records download URLs without their user names, passwords and token parameters, so a cache built with private packages holds no secret.

When production and dev jobs prefetch separately, add a suffix so they don't overwrite each other:

```shell
pico install --frozen --download-only --no-scripts --no-dev   # key: pico-<os>-<arch>-<hash>-prod
pico install --frozen --download-only --no-scripts            # key: pico-<os>-<arch>-<hash>-dev
```

## One file instead of a directory

Some CI systems cache single files more easily than directories. `pico store export` writes the packages the current project installed to one file, and `pico store import` adds them to an empty store on another machine, checking every file against its hash:

```shell
pico store export pico-store.tar
pico store import pico-store.tar
pico install --frozen --offline
```

An export holds package files and the records that find them, nothing else: no leases, lock files, caches or credentials.

## When something is missing

| Exit code | Cause |
| --- | --- |
| 4 | `--frozen` found no `pico.lock`, a `composer.lock` changed after `pico.lock`, or a lock that no longer matches `composer.json` |
| 1 | `--offline` found inputs the machine lacks. It lists all of them and changes nothing |

The output in CI is plain text, one line at a time, with no colors or redraws. Run the prefetch again with the network on to fill what is missing.

## What offline covers

An offline install never contacts a repository, never downloads a package or a patch, and never fetches from a version control remote. It skips `notify-on-install` and refuses `--audit`; run `pico audit` in a step with the network on. Scripts and plugins run with `COMPOSER_DISABLE_NETWORK=1`, so code that uses Composer's downloaders stays offline too.

Pico can't stop PHP code that opens its own connections. To rule that out, run the install with no network at all:

- `docker run --network none` for a container job
- `unshare -n --map-current-user pico install --frozen --offline` on Linux, where unprivileged user namespaces are allowed
- `sandbox-exec -p '(version 1)(allow default)(deny network*)' pico install --frozen --offline` on macOS
