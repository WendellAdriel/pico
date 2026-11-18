# show

```shell
pico show
pico show vendor/package
```

`pico show` lists the installed packages with their versions and descriptions. Descriptions are cut to fit the terminal width. `pico info` is the same command.

```text
 Installed packages  3
  acme/dep   1.0.3  Helpers for acme/lib
  acme/lib   1.2.0  A library with a rather long description that does not ...
  acme/tool  3.1.0  Dev tool
```

That is the layout in a color terminal. Piped, or with `--no-ansi`, `show` prints Composer's columns:

```text
acme/dep  1.0.3 Helpers for acme/lib
acme/lib  1.2.0 A library with a rather long description that does not fit ...
acme/tool 3.1.0 Dev tool
```

A name with a `*`, such as `pico show 'acme/*'`, filters the list. A name without one shows that package's details: description, versions, license, source, dist, install path, autoload rules, requirements, suggestions, provides, conflicts and replaces. A second argument picks a version by constraint, such as `pico show acme/devpkg 1.x-dev`.

## What to list

| Option | Effect |
| --- | --- |
| `--locked` | List the packages in the lock instead of `vendor/`. Without `composer.lock`, Pico reads `pico.lock`. |
| `-p`, `--platform` | List PHP, its extensions and libraries, with the `platform` setting applied. |
| `-s`, `--self` | Show the root package. With `--locked` or `--installed`, add it to the list. |
| `-D`, `--direct` | List only the packages that `composer.json` requires. |
| `--no-dev` | Leave out the packages only `require-dev` needs. |

## How to print it

| Option | Effect |
| --- | --- |
| `-N`, `--name-only` | Print only the names. |
| `-P`, `--path` | Print where each package is installed. |
| `-t`, `--tree` | Draw the requirements of each package that `composer.json` requires, down to the packages that need nothing else. |
| `-f`, `--format=json` | Print the list, the details or the tree as JSON. |
| `-A`, `--sort-by-age` | Sort the list by release date, oldest first. |

`--strict` exits with code 1 when the list has packages, as Composer does when it has no latest versions to compare with.

## Not supported yet

`--latest`, `--outdated`, `--all` and `--available` need package metadata from your repositories, and Pico stops with an error for them. `--ignore`, `--major-only`, `--minor-only`, `--patch-only`, `--cooldown-period`, `--ignore-platform-req` and `--ignore-platform-reqs` only change the output together with `--latest` or `--outdated`.

## Differences from Composer

Pico doesn't load plugins for this command. Paths are the standard ones, even for packages that a plugin would install somewhere else.

When a package's folder is missing, `--path` prints `null` for it in the list, where Composer stops with an error.
