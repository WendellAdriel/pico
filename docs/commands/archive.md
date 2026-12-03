# archive

```shell
pico archive --format=zip
```

`pico archive` packs a package's files into an archive, as you would ship them. Without a package name it archives your project. With one, Pico fetches that package and archives it.

```text
  pico  archive  composer.json · zip

  ✓ Applied .gitattributes and archive excludes

  ╭─ Archive ──────────────────────╮
  │ file    acme-app-1.2.0.zip     │
  │ folder  .                      │
  │ files   4 included, 3 excluded │
  │ size    886 B                  │
  ╰────────────────────────────────╯

  ✓ Archived the root package  ·  2 ms
```

## Archiving a package

```shell
pico archive acme/lib 1.0.0
```

Pico looks the package up in the installed packages first, then in your project's repositories. Outside a project it searches packagist.org. The version is a constraint, and a stability suffix such as `@dev` lowers the minimum stability for the search. When several versions match, Pico takes the best one and the output names it; pass a version to pick another.

## What goes in

Pico leaves out:

- the paths `.gitattributes` marks `export-ignore`, and the ones a `-export-ignore` line brings back,
- the paths listed in the manifest's `archive.exclude`, in gitignore syntax, where `!` brings a path back,
- version control folders such as `.git`,
- earlier archives of the same package, so archiving into your project folder doesn't pack the last archive.

Everything else goes in, `vendor/` included, so add `/vendor` to `archive.exclude` if you don't want it. `--ignore-filters` turns off the first two rules.

The manifest's `archive.name` replaces the package name in the file name. A fetched package uses the `archive` settings of its own `composer.json`.

## The file name

Pico names the archive `<name>-<version>` followed by short references that make the name unique, and the format's extension, the same way Composer does. `--file` sets the name instead; Pico still adds the extension.

## Scripts

The `pre-archive-cmd` and `post-archive-cmd` scripts run before and after the archive, in a project. `post-archive-cmd` only runs when the archive was written.

## Options

| Option | What it does |
|---|---|
| `--format`, `-f` | `tar` (the default), `tar.gz`, `tar.bz2` or `zip`. The `archive-format` setting changes the default. |
| `--dir` | The folder to write the archive into, created when missing. Defaults to the `archive-dir` setting, `.` by default. |
| `--file` | The archive's file name, without the extension. |
| `--ignore-filters` | Ignores `.gitattributes` and `archive.exclude`. |

Pico writes `tar.bz2` on every system. Composer needs PHP's bz2 extension for it.
