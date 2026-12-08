# store

```shell
pico store <action>
```

`pico store` shows and manages the [package store](/configuration#pico-s-package-store) that all your projects install from. Composer has no such command.

| Action | What it does |
| --- | --- |
| `path` | Prints where the store is. |
| `status [--entries]` | Shows what the store holds, how much disk it takes, and how much it saves. |
| `verify` | Checks every stored file against its hash. Changes nothing. |
| `repair` | Removes what `verify` reports. |
| `prune [--keep=7d]` | Removes packages no project used within the time given. |
| `delete <package>...` | Removes packages from the store. |
| `export <file> [--all]` | Writes the current project's packages to a file. |
| `import <file>` | Adds the packages of an export. |

`status`, `verify` and `export` only read the store, so they work on a read-only store too. The other actions fail on one and change nothing.

On a color terminal, Pico draws a report. Piped, or with `--no-ansi`, it prints one fact per line, which scripts can read. `status`, `verify` and `prune` also take `--format json`.

## status

```text
  pico  store  status  ~/.local/share/pico/store

  ╭─ Store ────────────────────────────────────────────────────╮
  │ Packages  2           2 in use · 0 unused                  │
  │ Files     3           12.3 KB on disk                      │
  │ Projects  2                                                │
  ╰────────────────────────────────────────────────────────────╯

  ╭─ Disk reuse ───────────────────────────────────────────────╮
  │ Linked    2 projects  8.19 KB not stored twice             │
  │ Cloned    0 projects  shared blocks, not counted           │
  │ Copied    0 projects  no reuse, or clones on btrfs and XFS │
  ╰────────────────────────────────────────────────────────────╯

  2 packages  ·  12.3 KB  ·  8.19 KB reused
```

Sizes are the disk space files take, each file counted once, not the sum of file sizes. The space linked projects save is each file's disk space times the number of projects that link it. Clones share disk blocks too, but the filesystem doesn't say how many, so Pico counts the projects and gives no figure.

`--entries` lists every package with its version, size, and how many projects use it. The store doesn't record package names: Pico reads them from the `pico.lock` of the projects that use each package and of the current directory. A package no project uses shows its ID instead.

## verify and repair

`verify` rehashes every stored file and exits with code 1 when something is wrong: a file that changed or went missing, a package record a crash left damaged, or a download key that holds a credential, which earlier Pico versions could record. It changes nothing. `repair` removes those packages and records, and the next install downloads the packages again.

## prune

`prune` removes the packages no project used within `--keep` (7 days by default, written as `7d` or `36h`), then the files no remaining package uses. A package a project still uses is always kept, whatever its age, and so are the projects' `vendor/` folders. The leases of projects that no longer exist go too. Files stored within the last hour stay until a later prune, so an install running at the same time keeps the files it is adding.

## delete

```shell
pico store delete acme/lib:1.0.0
pico store delete acme/lib
pico store delete sha256-Y3J8hnJ6xTS8rwE9OWgXITjyhmouSHqRH41aSDqyWZc=
```

Name a package with its version, without one for every stored version, or by its ID from `status --entries`. Pico refuses to delete a package a project uses, and lists those projects:

```text
  ╭─ ✗ acme/lib 1.0.0 is in use ──────────────────────────────────────────────────╮
  │ Nothing was deleted. These projects use it, and their vendor/ stays as it is: │
  ├───────────────────────────────────────────────────────────────────────────────┤
  │ ~/code/shop                                                                   │
  │ ~/code/admin                                                                  │
  │                                                                               │
  │ Try                                                                           │
  │ › pico store delete acme/lib:1.0.0 --force deletes it anyway                  │
  ╰───────────────────────────────────────────────────────────────────────────────╯
```

With `--force`, those projects keep their `vendor/` and download the package on their next install. The files of a deleted package go with the next `prune`, so an install running at the same time keeps the files it uses.

## export and import

```shell
pico store export store.tar
pico store import store.tar
```

`export` writes the packages the current project installed, or with `--all` every package in the store, to a file, or to stdout with `-`. A failed export leaves an earlier file at that path as it was. `import` adds them to another machine's store, from a file or from stdin with `-`, and checks every file against its hash first. After an import, `pico install --frozen --offline` installs the project without the network. [Pico in CI](/ci) shows where this fits in a CI job.

An export holds package files and the records that find them, nothing else: no leases, lock files, caches or credentials. Download keys an older Pico recorded with a token or a password lose them on export. `import` refuses an export whose keys hold a credential, and records no key from it.
