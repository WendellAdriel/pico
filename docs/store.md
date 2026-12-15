# The store

Composer unpacks every package into each project's `vendor/`. Pico downloads each package version once into a store that all your projects share, then fills each `vendor/` from it. Ten copies of a Laravel project take 286 MB with Pico against 806 MB with Composer, and an install whose packages are already in the store takes 140 ms against Composer's 1,471 ms ([Performance](/performance)).

The store also makes installs work without the network: once a project's packages are in it, `pico install --frozen --offline` rebuilds `vendor/` anywhere. [Pico in CI](/ci) builds on that.

## Where it lives and how vendor/ gets its files

Pico keeps every package it downloads in one store shared by all your projects, and puts the files into each project's `vendor/` from there. The store lives in `$XDG_DATA_HOME/pico/store` (usually `~/.local/share/pico/store`) on Linux and in `~/Library/Application Support/pico/store` on macOS. Set `PICO_STORE_DIR` to move it. [`pico store`](/commands/store) shows what it holds and manages it.

By default, Pico clones files into `vendor/` where the filesystem supports it (btrfs, XFS, APFS). A clone is a private file that shares disk space with the store until either one changes, so a change in one project's `vendor/` never reaches another project.

On filesystems that can't clone, such as ext4 and NTFS, Pico hardlinks files from the store instead. Pico tries a clone and a link once per install, on a small test file, and copies when neither works, for example when the store and the project are on different filesystems.

`PICO_STORE_MODE` overrides the choice:

- `copy` gives each project private files: clones where the filesystem supports them, copies otherwise.
- `hardlink` links files even where Pico could clone them.

```shell
export PICO_STORE_MODE=copy
pico install
```

The new mode applies to the packages the next install writes.

## Hardlinks

A hardlink is the same file in two places, so it comes with risks:

- Changing a file in `vendor/` in place, with an editor or a patch tool that writes into the file, changes it in the store and in every project that links it. So does `chmod` or `touch`.
- Tools that replace a file (write a new one, then rename it over the old one) keep the change in that project, as do deleting a file and `pico install` itself.
- Executable files are always copied, because a linked file shares its permissions with the store.
- Composer plugins and packages with patches are always copied. Plugins often write into their own folder as they run, as phpstan/extension-installer does with its generated config. A plugin that an earlier version of Pico linked stays linked until you run `pico reinstall` for it.
- Linked files carry a fixed modification time between 1980 and 2020, derived from their content. PHP's opcache and other tools still see a new time when a package changes, because different content has a different time.

Before Pico links a file into a project, it checks the store's copy. A file whose permissions or time changed, but whose content is the same, is restored. A file whose content changed is removed from the store, and Pico downloads that package again, with a warning. Projects that already linked the changed file keep it until you reinstall the package there. Pico doesn't notice a change that keeps the file's size, permissions and time, which only happens when a tool restores the old time on purpose.

If you edit files in `vendor/` in place, set `PICO_STORE_MODE=copy`.

## Look after the store

[`pico store`](/commands/store) shows and manages it:

```shell
pico store status      # what it holds, and the disk it saves
pico store verify      # rehash every file, change nothing
pico store prune       # drop packages no project used for 7 days
```

`prune` never removes a package a project still uses, and leaves every `vendor/` as it is.

## Who can change the store

The store holds the code every project installs from, so treat write access to it like write access to those projects. Pico checks each download as it enters the store: against the repository's `dist.shasum` when there is one, and against the package's `integrity` in `pico.lock` when the lock has it. After that, Pico trusts the files it holds. An install that finds a package in the store compares the lock's `integrity` with the store's record for that package, but doesn't rehash its files on every run. `pico store verify` rehashes them all. With hardlinks, a project's `vendor/` and the store share files, so whoever can write to one project's `vendor/` can change the store too ([Hardlinks](#hardlinks)).

The store lives in your home directory by default, so only your account can write to it. Point `PICO_STORE_DIR` at a shared directory only for accounts that trust each other, such as one CI user and its jobs. A store that `pico store import` brings in is rehashed in full before Pico uses any of it.
