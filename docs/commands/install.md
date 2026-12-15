# install

```shell
pico install
```

`pico install` installs the versions your lock file lists into `vendor/`, then writes the autoloader and the bin proxies in `vendor/bin`. It takes Composer's options, and `pico install --help` lists them. Without a lock file it resolves your requirements and writes one first, as [`pico update`](/commands/update) does.

## Lock files

Pico keeps its own lock file, `pico.lock`, next to `composer.json`. It is a YAML file, smaller than `composer.lock`, and records a content hash for every package, so a later install can tell when a download no longer has the same files. [Project files](/files#pico-lock) shows its format.

- **A project with only `composer.lock`.** The first install reads it, writes `pico.lock` from it, and leaves `composer.lock` as it is.
- **A project with both files.** Pico writes them together. If Composer changes `composer.lock` afterwards, the next install reads it again and says so.
- **A new project.** Pico writes `pico.lock` only, and records that choice in `pico.config.yaml` as `composer-lock: false`. Set it to `true` to get a `composer.lock` too.

With `composer-lock` on, an install that finds `composer.lock` missing writes it again from the registry, for exactly the versions `pico.lock` lists.

## Installing in CI

```shell
pico install --frozen
```

`--frozen` installs exactly what the lock files say and never writes them. It exits with code 4 when there is no `pico.lock`, when `composer.lock` changed after `pico.lock` was written, or when the lock no longer matches `composer.json`. Commit `pico.lock` so that CI has it. [Pico in CI](/ci) has a complete workflow with caching.

Every content hash in `pico.lock` is checked, with or without `--frozen`. A package whose files differ from its hash stops the install, and the error names the package.

### Prefetching packages

```shell
pico install --frozen --download-only --no-scripts
pico install --frozen --download-only --no-scripts --no-dev
```

A prefetch puts every locked package into the [package store](#the-package-store) and leaves `vendor/` alone. With `--frozen`, it also downloads the remote patch files the project applies into the patches cache. Add `--no-dev` to fetch only what production needs. Run it in a step that has network access, then cache the store for later jobs. `--download-only` still runs `pre-install-cmd` and `post-install-cmd`, as Composer does, and a script that needs `vendor/` fails there, so prefetch with `--no-scripts`.

### Installing offline

```shell
pico install --frozen --offline
```

`--offline` installs only from what the machine already has: the package store, the git mirrors in `cache-vcs-dir`, and the patches cache. Setting `PICO_OFFLINE=1` does the same for every `pico install`, including ones a script starts. Use it together with `--frozen` in CI.

Pico checks every input before it changes anything. When something is missing, it lists all of it, exits with code 1, and leaves `vendor/` and the lock files as they were:

```text
  ╭─ ✗ Offline install is missing 2 inputs ──────────────╮
  │ Nothing was changed. These are not on this machine:  │
  ├──────────────────────────────────────────────────────┤
  │ acme/lib    1.0.0  not in the store                  │
  │ acme/tools  1.0.0  not in the store · dev            │
  │                                                      │
  │ Try                                                  │
  │ › pico install --frozen --download-only while online │
  ╰──────────────────────────────────────────────────────╯
```

An offline install never contacts a repository, never downloads a package or a patch, and never fetches from a git, hg, svn, fossil or perforce remote. A package installed from git source needs its commit in the git mirror, which a prefetch fills. Packages installed from other version control systems always need the network. Without a lock file there is nothing to install offline, so `--offline` stops before resolving. It also skips `notify-on-install`. `--audit` cannot run offline, so Pico refuses `--offline --audit` instead of skipping the audit. Run `pico audit` later with the network on.

Scripts and plugins run with `COMPOSER_DISABLE_NETWORK=1`, so code that uses Composer's downloaders stays offline too. Pico cannot stop PHP code that opens its own connections. To rule that out, run the install in a sandbox without a network, such as `docker run --network none` or `unshare -n`.

Without `--offline`, an install already takes each package from the store when it is there and only downloads what is missing. `--offline` makes that strict: a missing package fails the install instead of being downloaded.

## The package store

Pico downloads each package once into a store shared by all your projects and fills `vendor/` from there. [The store](/store) explains where the store lives and how files get into `vendor/`.

## If an install is interrupted

Run the same command again. Pico journals every change it makes to `vendor/`, so the next run keeps each package move that `installed.json` already records and rolls back any other. Lock files and `installed.json` are written whole, so a stopped run never leaves half a file. Scripts are the exception: Pico can't undo what a script already did.

If the machine crashed or ran out of disk during the install, also check the store:

```shell
pico store verify
pico store repair   # only when verify reports a problem
pico install
```

`repair` removes damaged packages from the store, and the install downloads them again.

A package whose folder in `vendor/` was deleted counts as not installed, as in Composer. `pico install` puts it back, and until then `show` and `dump-autoload` leave it out.

## Scripts

The install runs the project's `pre-install-cmd`, package, autoload and `post-install-cmd` scripts, as [Scripts](/scripts) lists. `--no-scripts` skips them.

## Not supported yet

- **Plugins.** See [Plugins](/plugins) for what plugins can do and the few things that still stop the install.
