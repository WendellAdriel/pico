# Workspaces

A workspace is a folder of PHP projects that live together, such as a monorepo with a few applications and the libraries they share. Pico finds the projects, works out which ones use each other, and runs commands in them with [`pico workspace`](/commands/workspace).

Each project in a workspace stays a normal project. It keeps its own `composer.json` (or `pico.yaml`) and its own lock, resolves its dependencies on its own, and installs the same way with Composer. Two applications can therefore use different versions of the same package, and the store still keeps one copy of each version.

## Declare the members

List the projects in `pico.config.yaml` at the workspace root, as globs relative to that file:

```yaml
workspace:
  - apps/*
  - packages/**
  - "!packages/legacy"
```

- `*` matches one folder name and `**` any number of folders.
- An entry that starts with `!` leaves out what it matches, wherever it stands in the list.
- A glob only matches folders that hold a `composer.json` or a `pico.yaml`. Pico never looks inside `vendor/` or folders whose name starts with a dot, and it doesn't follow symlinked folders.
- Globs stay inside the root: an entry with `..` or an absolute path is an error.
- An entry that matches nothing is a warning.

The root is a member too when it has its own `composer.json` or `pico.yaml`, such as an application that keeps its libraries in `packages/`. Otherwise it only holds the list.

Each member is named by the `name` in its manifest, or by its path when it has none. Two members with the same name are an error.

Only the member list comes from the root. Each member's own `pico.config.yaml` and `composer.json` settings apply to that member alone.

## Which workspace a folder belongs to

Pico looks for the nearest `pico.config.yaml` with a `workspace` list, from the current folder upward. A workspace applies when you are at its root or inside one of its members.

A member can list members of its own. Inside that member, its own list is the workspace. From the outer root, its list expands too, so a command there covers the whole tree, and a folder that both lists match counts once.

## Local packages

Members use each other the way Composer projects always have, through a [`path` repository](https://getcomposer.org/doc/05-repositories.md#path) and a normal constraint:

```json
{
    "require": {
        "acme/lib": "@dev"
    },
    "repositories": [
        {"type": "path", "url": "../../packages/*"}
    ]
}
```

A member depends on another member when it requires that member's name and one of its path repositories reaches that member's folder. A member that requires another member's name without such a repository gets that package from a registry instead, and `pico workspace validate` warns about it.

Pico never adds repositories or changes constraints, so a member works the same with plain Composer.

### Versions of local packages

A local package gets its version the way Composer gives it one, in this order:

1. `options.versions` on the path repository
2. the `version` field in the package's `composer.json`
3. the branch it is on, or its `branch-alias`
4. `dev-main`

In a monorepo all members are on the same branch, so a library usually is something like `dev-main`, which `^1.2` doesn't accept. Require it with `@dev` or `*@dev`, set `options.versions`, or give the library a `version` field. `pico workspace validate` warns when a constraint doesn't accept the local version.

## Locks and the store

Each member has its own lock, written next to its manifest. A local package is locked with a relative path, so the lock works on any machine, and it is linked or copied into `vendor/`, never put in the store, because its files are your source code.
