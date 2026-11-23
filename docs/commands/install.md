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

`--frozen` installs exactly what the lock files say and never writes them. It exits with code 4 when there is no `pico.lock`, when `composer.lock` changed after `pico.lock` was written, or when the lock no longer matches `composer.json`. Commit `pico.lock` so that CI has it.

Every content hash in `pico.lock` is checked, with or without `--frozen`. A package whose files differ from its hash stops the install, and the error names the package.

## The package store

Pico downloads each package once into a store shared by all your projects and fills `vendor/` from there. [Configuration](/configuration#pico-s-package-store) explains where the store lives and how files get into `vendor/`.

## Not supported yet

- **Scripts.** If `composer.json` defines a script for an event the install would fire, such as `post-install-cmd`, Pico stops before changing anything. Run with `--no-scripts` to install without them.
- **Plugins.** A lock that installs a Composer plugin stops the install too. Run with `--no-plugins` to install plugins as plain packages, or turn the plugin off in `allow-plugins`. cweagans/composer-patches 2 is the exception: Pico applies its patches itself, as [patch](/commands/patch) explains.
- **`--audit`.** Pico can't audit packages yet, so `--audit` fails.
